package main

// «Усиление» слабой раздачи.
//
// Раздача без пиров или с черепашьей скоростью чаще всего жива, а не мертва:
// у неё мало трекеров, а у сервера выключены DHT и обмен пирами, или стоит
// низкий предел соединений. Это чинится без человека:
//   - к раздаче добавляются публичные трекеры — повторным добавлением магнита
//     с &tr=. Сервер сливает трекеры в уже идущую раздачу, показ не
//     прерывается;
//   - настройки сервера, мешающие найти пиров, исправляются (planBoost).
//     TorrServer применяет настройки, перезапуская торрент-клиент, и все
//     раздачи на секунду закрываются, — поэтому этот шаг делается по запросу
//     (settings=true): интерфейс просит его, только когда показ и так стоит.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// boostTrackers — открытые трекеры с долгой историей. Список нарочно короткий:
// трекер, который не отвечает, только тратит соединения.
var boostTrackers = []string{
	"udp://tracker.opentrackr.org:1337/announce",
	"udp://open.stealth.si:80/announce",
	"udp://tracker.torrent.eu.org:451/announce",
	"udp://exodus.desync.com:6969/announce",
	"udp://explodie.org:6969/announce",
	"udp://tracker.dler.org:6969/announce",
	"udp://open.demonii.com:1337/announce",
	"udp://tracker.theoks.net:6969/announce",
	"http://retracker.local/announce",
	"udp://retracker.lanta-net.ru:2710/announce",
	"udp://opentor.net:6969",
}

var reBTIH = regexp.MustCompile(`(?i)^[0-9a-f]{40}$`)

// boostLink — магнит раздачи с добавленными трекерами и число добавленных.
// Магнит может прийти пустым: тогда он собирается из хеша.
func boostLink(magnet, hash string) (string, int, error) {
	magnet = strings.TrimSpace(magnet)
	hash = strings.ToLower(strings.TrimSpace(hash))
	if !strings.HasPrefix(strings.ToLower(magnet), "magnet:?") {
		if !reBTIH.MatchString(hash) {
			return "", 0, errors.New("нужен магнит или хеш раздачи")
		}
		magnet = "magnet:?xt=urn:btih:" + hash
	}
	have := map[string]bool{}
	if i := strings.IndexByte(magnet, '?'); i >= 0 {
		if q, err := url.ParseQuery(magnet[i+1:]); err == nil {
			for _, tr := range q["tr"] {
				have[strings.ToLower(strings.TrimSpace(tr))] = true
			}
		}
	}
	var b strings.Builder
	b.WriteString(magnet)
	added := 0
	for _, tr := range boostTrackers {
		if have[strings.ToLower(tr)] {
			continue
		}
		b.WriteString("&tr=")
		b.WriteString(url.QueryEscape(tr))
		added++
	}
	return b.String(), added, nil
}

// boostPlan — что поменять в настройках сервера и что только сказать.
type boostPlan struct {
	Sets    map[string]any `json:"-"`
	Changes []string       `json:"changes"`
	Notes   []string       `json:"notes"`
}

func setsBool(m map[string]any, k string) bool {
	b, _ := m[k].(bool)
	return b
}

func setsNum(m map[string]any, k string) float64 {
	switch v := m[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

// planBoost — чистая функция: по текущим настройкам TorrServer возвращает
// исправленные (полный набор — сервер обнуляет неприсланные поля) и список
// изменений словами. Ограничения, которые человек мог поставить намеренно
// (скорость, отдача, шифрование), не трогаются — о них только сообщается.
func planBoost(cur map[string]any) boostPlan {
	p := boostPlan{Sets: map[string]any{}}
	for k, v := range cur {
		p.Sets[k] = v
	}
	enable := func(key, what string) {
		if setsBool(cur, key) {
			p.Sets[key] = false
			p.Changes = append(p.Changes, what)
		}
	}
	enable("DisableDHT", "включён DHT — пиры ищутся и без трекеров")
	enable("DisablePEX", "включён обмен пирами (PEX)")
	enable("DisableUTP", "включён протокол uTP")
	enable("DisableTCP", "включены соединения TCP")
	if m := setsNum(cur, "RetrackersMode"); m == 0 || m == 2 {
		p.Sets["RetrackersMode"] = 1
		p.Changes = append(p.Changes, "к раздачам добавляются ретрекеры")
	}
	if n := setsNum(cur, "ConnectionsLimit"); n > 0 && n < 50 {
		p.Sets["ConnectionsLimit"] = 50
		p.Changes = append(p.Changes, fmt.Sprintf("соединений на раздачу: %d → 50", int(n)))
	}
	if n := setsNum(cur, "CacheSize"); n > 0 && n < 256*mb {
		p.Sets["CacheSize"] = int64(256 * mb)
		p.Changes = append(p.Changes, fmt.Sprintf("кэш: %d → 256 МБ", int(n/mb)))
	}
	if n := setsNum(cur, "ReaderReadAHead"); n > 0 && n < 90 {
		p.Sets["ReaderReadAHead"] = 95
		p.Changes = append(p.Changes, fmt.Sprintf("чтение вперёд: %d%% → 95%%", int(n)))
	}
	if _, ok := cur["ResponsiveMode"]; ok && !setsBool(cur, "ResponsiveMode") {
		p.Sets["ResponsiveMode"] = true
		p.Changes = append(p.Changes, "включён отзывчивый режим — данные отдаются плееру сразу")
	}
	if n := setsNum(cur, "DownloadRateLimit"); n > 0 {
		p.Notes = append(p.Notes, fmt.Sprintf("стоит предел скорости загрузки %d КБ/с — снимите его в настройках сервера, если он не нужен", int(n)))
	}
	if setsBool(cur, "DisableUpload") {
		p.Notes = append(p.Notes, "отдача выключена — пиры охотнее раздают тем, кто отдаёт сам")
	}
	if setsBool(cur, "DisableUPNP") {
		p.Notes = append(p.Notes, "UPnP выключен — к серверу не подключаются сами; включите его, если роутер это позволяет")
	}
	if setsBool(cur, "ForceEncrypt") {
		p.Notes = append(p.Notes, "включено только шифрованное соединение — пиров меньше")
	}
	return p
}

// tsPostJSON — запрос к активному серверу с паролем профиля.
func tsPostJSON(path string, body any, out any, timeout time.Duration) error {
	prof := curCfg().active()
	if prof == nil {
		return errors.New("нет активного сервера")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(prof.URL, "/")+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if prof.User != "" {
		req.SetBasicAuth(prof.User, prof.Pass)
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return errors.New("сервер недоступен")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("сервер ответил кодом %d", resp.StatusCode)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		return dec.Decode(out)
	}
	return nil
}

// boostRestartPause — сколько ждать, пока сервер поднимет торрент-клиент
// после смены настроек (сам он ждёт по секунде до и после).
var boostRestartPause = 2500 * time.Millisecond

// apiBoost — POST {hash, magnet, settings, dry}: добавить раздаче трекеры и,
// если settings, исправить настройки сервера. Без раздачи и с settings —
// только настройки (кнопка в Настройках); dry — только сказать, что
// изменилось бы, ничего не трогая. Ответ: {ok, trackers, changes, notes,
// restarted}.
func (c *Comp) apiBoost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "только POST")
		return
	}
	var in struct {
		Hash     string `json:"hash"`
		Magnet   string `json:"magnet"`
		Settings bool   `json:"settings"`
		Dry      bool   `json:"dry"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "неразборчивый запрос")
		return
	}
	readPlan := func() (boostPlan, error) {
		var cur map[string]any
		if err := tsPostJSON("/settings", map[string]any{"action": "get"}, &cur, 10*time.Second); err != nil {
			return boostPlan{}, err
		}
		if cur == nil {
			return boostPlan{}, errors.New("пустой ответ")
		}
		return planBoost(cur), nil
	}
	if in.Dry {
		plan, err := readPlan()
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, "настройки сервера не прочитаны: "+err.Error())
			return
		}
		jj(w, map[string]any{"ok": true, "dry": true, "changes": nonNil(plan.Changes), "notes": nonNil(plan.Notes)})
		return
	}
	torrent := strings.TrimSpace(in.Hash) != "" || strings.TrimSpace(in.Magnet) != ""
	var link string
	added := 0
	if torrent || !in.Settings {
		var err error
		if link, added, err = boostLink(in.Magnet, in.Hash); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	addTorr := func() error {
		if link == "" {
			return nil
		}
		// В базу не пишем: трекеры нужны идущей раздаче, а запись в базу
		// трогала бы название и постер, которые там уже лежат.
		return tsPostJSON("/torrents", map[string]any{"action": "add", "link": link, "save_to_db": false}, nil, 20*time.Second)
	}
	out := map[string]any{"ok": true, "trackers": added, "changes": []string{}, "notes": []string{}, "restarted": false}
	if err := addTorr(); err != nil {
		writeJSONError(w, http.StatusBadGateway, "трекеры не добавлены: "+err.Error())
		return
	}
	if in.Settings {
		plan, err := readPlan()
		if err != nil {
			out["notes"] = []string{"настройки сервера не прочитаны"}
			jj(w, out)
			return
		}
		out["notes"] = nonNil(plan.Notes)
		if len(plan.Changes) > 0 {
			if err := tsPostJSON("/settings", map[string]any{"action": "set", "sets": plan.Sets}, nil, 30*time.Second); err != nil {
				out["notes"] = append(nonNil(plan.Notes), "настройки не сохранены: "+err.Error())
			} else {
				out["changes"] = plan.Changes
				out["restarted"] = true
				// Сервер закрыл раздачи, перезапуская клиент: эта нужна снова.
				time.Sleep(boostRestartPause)
				_ = addTorr()
			}
		}
	}
	jj(w, out)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
