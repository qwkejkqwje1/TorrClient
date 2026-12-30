package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTopEarlyThenCombined(t *testing.T) {
	var hits atomic.Int32
	var release sync.Once
	gate := make(chan struct{})
	unblock := func() { release.Do(func() { close(gate) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Query().Get("q") != "" {
			t.Error("неожиданный поиск по названию")
		}
		cat := r.URL.Query().Get("cat")
		if cat == "5000" {
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprintf(w, `<rss><channel><item><title>Фильм %s</title><link>magnet:?xt=urn:btih:%s</link><pubDate>%s</pubDate></item></channel></rss>`, cat, strings.Repeat(cat[:1], 40), time.Now().Add(-time.Hour).Format(time.RFC3339))
	}))
	defer srv.Close()
	defer unblock()
	setCfg(&Config{RutorOff: true, TorznabSources: []TorznabSource{{Name: "Лента", URL: srv.URL, APIKey: "test"}}})
	defer setCfg(defaultConfig())
	topMu.Lock()
	old := topItem
	topItem.items = nil
	topMu.Unlock()
	defer func() { topMu.Lock(); topItem = old; topMu.Unlock() }()
	c := &Comp{}
	f := c.startTop(true)
	defer func() { unblock(); <-f.done }()
	if f != c.startTop(true) {
		t.Fatal("дублирование обновления")
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	c.apiTop24(rec, httptest.NewRequest("GET", "/api/top24?early=1", nil).WithContext(ctx))
	var out struct {
		Pending bool
		Items   []rutorItem
	}
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.Pending || len(out.Items) != 1 {
		t.Fatalf("нет первой страницы: %s", rec.Body.String())
	}
	t.Logf("первая страница до снятия блокировки: %v", time.Since(start))
	unblock()
	rec = httptest.NewRecorder()
	c.apiTop24(rec, httptest.NewRequest("GET", "/api/top24", nil))
	out.Pending = false
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || out.Pending || len(out.Items) != 2 || hits.Load() != 2 {
		t.Fatalf("неверный итог: %s, запросов %d", rec.Body.String(), hits.Load())
	}
}

func TestSeriesVoiceVLCOrderAndReturn(t *testing.T) {
	var commands []string
	active := 1
	do := func(_ context.Context, q string) ([]byte, error) {
		if q != "" {
			commands = append(commands, q)
			return nil, nil
		}
		if active == 1 {
			return []byte(`{"currentplid":1,"information":{"category":{"Stream 0":{"Type":"Video"},"Stream 1":{"Type":"Audio","Description":"LostFilm","Original_ID":"8"},"Stream 3":{"Type":"Audio","Description":"TVShows"}}}}`), nil
		}
		return []byte(`{"currentplid":2,"information":{"category":{"Поток 1":{"Тип":"Аудио","Описание":"TVShows"},"Поток 4":{"Тип":"Аудио","Описание":"Лостфильм","Идентификатор_оригинала":"15"}}}}`), nil
	}
	v := newSeriesVoice(&playerCtl{audio: vlcVoice(do)}, "LostFilm")
	for _, id := range []int{1, 1, 2, 2, 1} {
		active = id
		v.check(context.Background(), "abc", id, playerReading{PlaylistID: id})
	}
	if strings.Join(commands, ",") != "command=audio_track&val=8,command=audio_track&val=15,command=audio_track&val=8" {
		t.Fatal(commands)
	}
	if err := v.ctl.audio(context.Background(), playerReading{PlaylistID: 2}, 0, 2, "LostFilm"); !errors.Is(err, errVoiceChanged) {
		t.Fatal("старая команда дошла до другой серии")
	}
}

func TestSeriesVoiceMPVNativeID(t *testing.T) {
	sock, seen := fakeMpv(t)
	ctl := mpvCtl(sock)
	if err := ctl.audio(context.Background(), playerReading{Path: "http://x/stream?index=3"}, -1, 0, "LostFilm"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seen(), `["set_property","aid",7]`) {
		t.Fatal("не выбран настоящий id mpv")
	}
}

func TestSeriesVoiceMissingAndProbe(t *testing.T) {
	pauses := 0
	var chosen []int
	ctl := &playerCtl{pause: func(_ context.Context, on bool) error {
		if on {
			pauses++
		}
		return nil
	}, audio: func(_ context.Context, r playerReading, n, count int, want string) error {
		id, err := voiceID([]voiceTrack{{4, ""}, {9, ""}}, n, count, want)
		if err == nil {
			chosen = append(chosen, id)
		}
		return err
	}}
	v := newSeriesVoice(ctl, "Моя студия")
	v.probe = func(_ string, id int) ([]ffpStream, error) {
		title := "Другая"
		if id == 2 {
			title = "Моя студия"
		}
		return []ffpStream{{CodecType: "video"}, {CodecType: "audio"}, {CodecType: "subtitle"}, {CodecType: "audio", Tags: map[string]string{"TITLE": title}}}, nil
	}
	for _, id := range []int{1, 1, 1, 2, 2} {
		v.check(context.Background(), "x", id, playerReading{})
	}
	if pauses != 1 || len(chosen) != 1 || chosen[0] != 9 {
		t.Fatalf("паузы %d, выбор %v", pauses, chosen)
	}
	if newSeriesVoice(nil, "LostFilm") != nil || newSeriesVoice(ctl, "") != nil {
		t.Fatal("не нужен контроль дорожки")
	}
}
