package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// В отличие от флагов запуска, команды работающему плееру принимают его
// собственные ID дорожек. Они не обязаны совпадать ни с порядком аудио,
// ни с индексами ffprobe (например, при наличии субтитров).
type voiceTrack struct {
	id    int
	title string
}
type voiceCommand func(context.Context, playerReading, int, int, string) error

var errVoiceMissing = errors.New("нет подписанной дорожки с выбранной озвучкой")
var errVoiceChanged = errors.New("плеер уже перешёл к другой серии")

func voiceID(tracks []voiceTrack, ordinal, count int, wanted string) (int, error) {
	if len(tracks) == 0 {
		return 0, errors.New("плеер ещё не сообщил дорожки")
	}
	for _, t := range tracks {
		if releaseHasDub(t.title, wanted) {
			return t.id, nil
		}
	}
	// Если плеер не передал подпись, используем порядок из ffprobe только
	// при совпадении числа дорожек и отсутствии противоречащей студии.
	if ordinal >= 0 && count == len(tracks) && ordinal < count && len(dubsOf(tracks[ordinal].title)) == 0 {
		return tracks[ordinal].id, nil
	}
	return 0, errVoiceMissing
}

func mpvVoice(endpoint string) voiceCommand {
	return func(ctx context.Context, r playerReading, ordinal, count int, want string) error {
		reply, err := mpvCall(ctx, endpoint, []any{"get_property", "path"}, []any{"get_property", "track-list"})
		if err = mpvOK(reply, err); err != nil {
			return err
		}
		var path string
		if json.Unmarshal(reply[0].Data, &path) != nil || r.Path == "" || r.Path != path {
			return errVoiceChanged
		}
		var list []struct {
			Type, Title string
			ID          int
			External    bool
		}
		if err = json.Unmarshal(reply[1].Data, &list); err != nil {
			return err
		}
		var tracks []voiceTrack
		for _, t := range list {
			if t.Type == "audio" && !t.External && t.ID > 0 {
				tracks = append(tracks, voiceTrack{t.ID, t.Title})
			}
		}
		id, err := voiceID(tracks, ordinal, count, want)
		if err != nil {
			return err
		}
		return mpvOK(mpvCall(ctx, endpoint, []any{"set_property", "aid", id}))
	}
}

func vlcTracks(b []byte, r playerReading) ([]voiceTrack, error) {
	var status struct {
		Current     int `json:"currentplid"`
		Information struct{ Category map[string]map[string]any }
	}
	if err := json.Unmarshal(b, &status); err != nil {
		return nil, err
	}
	if r.PlaylistID < 0 || status.Current != r.PlaylistID {
		return nil, errVoiceChanged
	}
	type stream struct {
		n     int
		track voiceTrack
	}
	var streams []stream
	for key, fields := range status.Information.Category {
		if fields["Type"] != "Audio" && fields["Тип"] != "Аудио" {
			continue
		}
		_, suffix, ok := strings.Cut(key, " ")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(suffix)
		if err != nil || n < 0 {
			continue
		}
		id := n
		for _, k := range []string{"Original_ID", "Идентификатор_оригинала"} {
			if raw, exists := fields[k]; exists {
				id, err = strconv.Atoi(fmt.Sprint(raw))
				if err != nil || id < 0 {
					return nil, errors.New("VLC: неверный номер дорожки")
				}
			}
		}
		desc, _ := fields["Description"].(string)
		if desc == "" {
			desc, _ = fields["Описание"].(string)
		}
		streams = append(streams, stream{n, voiceTrack{id, desc}})
	}
	sort.Slice(streams, func(i, j int) bool { return streams[i].n < streams[j].n })
	var tracks []voiceTrack
	for _, s := range streams {
		tracks = append(tracks, s.track)
	}
	return tracks, nil
}

func vlcVoice(do func(context.Context, string) ([]byte, error)) voiceCommand {
	return func(ctx context.Context, r playerReading, ordinal, count int, want string) error {
		b, err := do(ctx, "")
		if err != nil {
			return err
		}
		tracks, err := vlcTracks(b, r)
		if err != nil {
			return err
		}
		id, err := voiceID(tracks, ordinal, count, want)
		if err != nil {
			return err
		}
		_, err = do(ctx, "command=audio_track&val="+strconv.Itoa(id))
		return err
	}
}

// Одна попытка на открытие, а не на уникальный файл: при возврате назад
// снова выбираем студию. Ручную смену звука внутри серии не отменяем.
type seriesVoice struct {
	ctl            *playerCtl
	wanted         string
	file, attempts int
	complete       bool
	probe          func(string, int) ([]ffpStream, error)
}

func newSeriesVoice(ctl *playerCtl, dub string) *seriesVoice {
	if ctl == nil || ctl.audio == nil || canonDub(dub) == "" {
		return nil
	}
	return &seriesVoice{ctl: ctl, wanted: canonDub(dub), probe: probeStreams}
}
func (v *seriesVoice) check(ctx context.Context, hash string, id int, r playerReading) {
	if id <= 0 || hash == "" || ctx.Err() != nil {
		return
	}
	if id != v.file {
		v.file, v.attempts, v.complete = id, 0, false
	}
	if v.complete {
		return
	}
	v.attempts++
	// Сначала спрашиваем сам плеер: обычно нужная метка уже там и больше
	// ничего запрашивать у TorrServer не приходится.
	err := v.ctl.audio(ctx, r, -1, 0, v.wanted)
	if errors.Is(err, errVoiceMissing) {
		streams, probeErr := v.probe(hash, id)
		if ctx.Err() != nil {
			return
		}
		if probeErr == nil {
			index, _, found := audioTrackFor(streams, v.wanted)
			count := 0
			for _, s := range streams {
				if strings.EqualFold(s.CodecType, "audio") {
					count++
				}
			}
			if !found {
				index = -1
			}
			// Повторная проверка текущего файла после сетевого запроса обязательна.
			err = v.ctl.audio(ctx, r, index, count, v.wanted)
		} else {
			// Повторно сверяем текущую серию, даже когда ffprobe не ответил.
			err = v.ctl.audio(ctx, r, -1, 0, v.wanted)
		}
	}
	if err == nil {
		v.complete = true
		return
	}
	if ctx.Err() != nil || errors.Is(err, errVoiceChanged) || v.attempts < 2 {
		return
	}
	v.complete = true
	msg := "Озвучка «" + v.wanted + "» не подтверждена. Выберите дорожку в меню «Аудио»."
	if errors.Is(err, errVoiceMissing) && v.ctl.pause != nil && v.ctl.pause(ctx, true) == nil {
		msg = "Серия на паузе. " + msg
	}
	if v.ctl.osd != nil {
		_ = v.ctl.osd(ctx, osdSafe(msg), 6500)
	}
	events.broadcast("dub-warning", map[string]any{"message": msg, "hash": hash, "index": id})
}
