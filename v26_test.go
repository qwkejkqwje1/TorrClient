package main

// Проверки версии 2.6: ТОП без rutor (Кинозал), подписки без повторных
// уведомлений, озвучка сериалов и усиление слабых раздач.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// ---------- Кинозал: обзор раздела ----------

// Свежие раздачи Кинозал датирует словами: «сегодня», «вчера». Без перевода в
// дату у них не было даты вовсе, и ТОП суток не отличал их от старых.
func TestKinozalRelativeDatesAndCategory(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.Local)
	row := func(date string, cat int) string {
		return fmt.Sprintf(`<td class="bt"><img src="/pic/cat/%d.gif"></td><td class="nam"><a href="/details.php?id=7" class="r1">Сериал (1 сезон: 1-4 серии из 8) / 2026 / ПМ (LostFilm) / WEB-DL (1080p)</a></td>`+
			`<td class='s'>3</td><td class='s'>4.2 ГБ</td><td class='sl_s'>12</td><td class='sl_p'>3</td><td class='s'>%s</td>`, cat, date)
	}
	it := parseKinozalRowAt(row("сегодня в 00:57", 45), "https://k", now)
	if it.Date != "01.11.2026" || it.Cat != 45 {
		t.Fatalf("сегодня: дата %q, раздел %d", it.Date, it.Cat)
	}
	it = parseKinozalRowAt(row("вчера в 20:30", 46), "https://k", now)
	if it.Date != "31.10.2026" || it.Cat != 46 {
		t.Fatalf("вчера: дата %q, раздел %d", it.Date, it.Cat)
	}
	it = parseKinozalRowAt(row("05.08.2026 в 21:08", 1), "https://k", now)
	if it.Date != "05.08.2026" {
		t.Fatalf("обычная дата: %q", it.Date)
	}
}

// Обзор раздела спрашивает раздел, срок и сортировку по сидам — те самые
// параметры формы Кинозала.
func TestKinozalBrowseAsksTheSectionBySeeds(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<table><tr class=bg><td class="bt"><img src="/pic/cat/45.gif"></td><td class="nam"><a href="/details.php?id=9" class="r1">Сериал / 2026 / WEB-DL</a></td><td class='s'>1</td><td class='s'>2 ГБ</td><td class='sl_s'>40</td><td class='sl_p'>2</td><td class='s'>сегодня в 01:00</td></tr></table>`)
	}))
	defer srv.Close()
	items, err := (&Comp{}).fetchKinozalPath(fmt.Sprintf(kinozalBrowseFmt, 1001, kzToday, 0), []string{srv.URL})
	if err != nil || len(items) != 1 {
		t.Fatalf("обзор не разобран: %v %+v", err, items)
	}
	if got.Get("c") != "1001" || got.Get("w") != "1" || got.Get("t") != "1" || got.Get("page") != "0" {
		t.Fatalf("параметры обзора: %v", got)
	}
	if items[0].Link != srv.URL+"/details.php?id=9" || items[0].Cat != 45 {
		t.Fatalf("строка: %+v", items[0])
	}
}

func TestDropKinozalAdult(t *testing.T) {
	out := dropKinozalAdult([]rutorItem{{Title: "a", Cat: 16}, {Title: "b", Cat: 1}, {Title: "c"}})
	if len(out) != 2 || out[0].Title != "b" || out[1].Title != "c" {
		t.Fatalf("раздел «Эротика» не отсеян: %+v", out)
	}
}

// Раздача Кинозала без магнита не повторяет ту же раздачу с rutor: то же
// название, год и размер в пределах 3 %.
func TestDropSameRelease(t *testing.T) {
	rut := []rutorItem{{Title: "Дюна: Часть вторая / Dune: Part Two (2024) WEB-DL 1080p | D", Size: "14.30 GB", Magnet: "magnet:?xt=urn:btih:aa"}}
	kz := []rutorItem{
		{Title: "Дюна: Часть вторая / Dune: Part Two / 2024 / ДБ / WEB-DL (1080p)", Size: "14.5 ГБ"},
		{Title: "Дюна: Часть вторая / Dune: Part Two / 2024 / ДБ / UHD BDRemux (2160p)", Size: "80 ГБ"},
		{Title: "Дюна / Dune / 2021 / ДБ / WEB-DL (1080p)", Size: "14.3 ГБ"},
	}
	out := dropSameRelease(kz, rut)
	if len(out) != 2 || strings.Contains(out[0].Title, "WEB-DL (1080p)") && strings.Contains(out[0].Title, "2024") {
		t.Fatalf("повтор не убран или убрано лишнее: %+v", out)
	}
	if got := dropSameRelease(kz, nil); len(got) != 3 {
		t.Fatalf("без раздач с магнитом ничего не убирается: %d", len(got))
	}
}

// Без rutor и индексаторов ТОП собирается с Кинозала.
func TestTop24FromKinozalAlone(t *testing.T) {
	setCfg(&Config{RutorOff: true})
	t.Cleanup(func() { setCfg(defaultConfig()) })
	saved := top24KinozalSource
	t.Cleanup(func() { top24KinozalSource = saved })
	top24KinozalSource = func(*Comp) ([]rutorItem, error) {
		return []rutorItem{{Title: "Б", Seed: 5, Link: "https://k/details.php?id=2"}, {Title: "А", Seed: 50, Link: "https://k/details.php?id=1"}}, nil
	}
	items, source, err := (&Comp{}).fetchTop24All()
	if err != nil || source != "kinozal" || len(items) != 2 || items[0].Title != "А" {
		t.Fatalf("ТОП с Кинозала: %v %q %+v", err, source, items)
	}
}

// Ряд раздела на Главной не пустеет вместе с rutor: тот же раздел с Кинозала.
func TestTopcatFallsBackToKinozal(t *testing.T) {
	setCfg(&Config{RutorOff: true})
	t.Cleanup(func() { setCfg(defaultConfig()) })
	saved := topcatKinozalSource
	t.Cleanup(func() { topcatKinozalSource = saved })
	asked := 0
	topcatKinozalSource = func(_ *Comp, cat int) ([]rutorItem, error) {
		asked = cat
		return []rutorItem{{Title: "Сериал", Seed: 9, Link: "https://k/details.php?id=1"}}, nil
	}
	rec := httptest.NewRecorder()
	(&Comp{}).apiTopcat(rec, httptest.NewRequest("GET", "/api/topcat?cat=seriali", nil))
	var resp struct {
		OK     bool        `json:"ok"`
		Source string      `json:"source"`
		Items  []rutorItem `json:"items"`
	}
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || resp.Source != "kinozal" || len(resp.Items) != 1 || asked != 1001 {
		t.Fatalf("раздел без rutor: %s (раздел Кинозала %d)", rec.Body.String(), asked)
	}
}

func TestPopularFallsBackToKinozal(t *testing.T) {
	setCfg(&Config{RutorOff: true})
	t.Cleanup(func() { setCfg(defaultConfig()) })
	saved := popularKinozalSource
	t.Cleanup(func() { popularKinozalSource = saved })
	asked := 0
	popularKinozalSource = func(_ *Comp, cat, page int) ([]rutorItem, error) {
		asked = cat
		return []rutorItem{{Title: "Сериал", Seed: 9}}, nil
	}
	rec := httptest.NewRecorder()
	(&Comp{}).apiPopular(rec, httptest.NewRequest("GET", "/api/popular?cat=4", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"source":"kinozal"`) || asked != 46 {
		t.Fatalf("«Популярное» без rutor: %d %s (раздел %d)", rec.Code, rec.Body.String(), asked)
	}
}

// ---------- подписки ----------

func TestParseEpisodePacksAndSeasons(t *testing.T) {
	cases := []struct {
		title     string
		s, e      int
		seasonSet bool
		multi     bool
	}{
		{"Дом Дракона / House of the Dragon [01x01-10 из 10] (2022) WEB-DL 1080p", 1, 10, true, false},
		{"Дом Дракона / House of the Dragon [02x01-08 из 08] (2024) WEB-DL 1080p", 2, 8, true, false},
		{"Дом Дракона / House of the Dragon [S02] (2024) WEB-DL", 2, 0, true, false},
		{"Дом Дракона / House of the Dragon [S01-S02] (2022-2024) WEB-DL", 1, 0, true, true},
		{"Дом Дракона (1-2 сезоны: 1-18 серии из 18) / 2022-2024", 1, 18, true, true},
		{"Сериал / Сезоны 1-3 / 1080p", 1, 0, true, true},
		{"Дом Дракона (2 сезон: 1-8 серии из 8) / House of the Dragon / 2024", 2, 8, true, false},
		{"Дом Дракона / House of the Dragon (2022) [1-10 из 10]", 0, 10, false, false},
		{"Видео 1920x1080 2024", 0, 0, false, false},
	}
	for _, c := range cases {
		in, ok := parseEpisodeInfo(c.title)
		if c.s == 0 && c.e == 0 {
			if ok {
				t.Errorf("%q: разобрано как серия %+v", c.title, in)
			}
			continue
		}
		if !ok || in.Season != c.s || in.Episode != c.e || in.SeasonSet != c.seasonSet || in.Multi != c.multi {
			t.Errorf("%q: получено %+v (%v), ждали %d/%d явный=%v собрание=%v", c.title, in, ok, c.s, c.e, c.seasonSet, c.multi)
		}
	}
}

// subsRun — проверка подписки с заданной выдачей; число объявлений.
func subsRun(c *Comp, items []rutorItem) int {
	return c.checkSubsWith(func(string) ([]rutorItem, error) { return items, nil }, true)
}

// Сценарий «Дома Дракона»: выдача трекеров меняется от проверки к проверке,
// в ней лежит пачка первого сезона «01x01-10» — и подписка присылала одни и
// те же «новые серии» раз за разом.
func TestSubsHouseOfTheDragonNoRepeats(t *testing.T) {
	useSubsStore(t)
	sub, err := addSub("Дом Дракона", "")
	if err != nil {
		t.Fatal(err)
	}
	c := &Comp{}
	s2 := rutorItem{Title: "Дом Дракона / House of the Dragon [02x01-08 из 08] (2024) WEB-DL 1080p | LostFilm", Seed: 300}
	s1pack := rutorItem{Title: "Дом Дракона / House of the Dragon [01x01-10 из 10] (2022) WEB-DL 1080p | LostFilm", Seed: 500}
	seasonless := rutorItem{Title: "Дом Дракона / House of the Dragon (2022) [1-10 из 10] BDRip", Seed: 90}
	old := rutorItem{Title: "Дом Дракона / House of the Dragon [02x01-05 из 08] (2024) WEB-DL 720p", Seed: 20}
	all := []rutorItem{s2, s1pack, seasonless}

	if got := subsRun(c, all); got != 0 {
		t.Fatalf("первая проверка объявила новизну: %d", got)
	}
	if sub.Season != 2 || sub.Episode != 8 {
		t.Fatalf("позиция после первой проверки: S%02dE%02d, ждали S02E08", sub.Season, sub.Episode)
	}
	// Ответ беднее прошлого — позиция не откатывается.
	if got := subsRun(c, []rutorItem{old, s1pack}); got != 0 {
		t.Fatalf("старая серия объявлена новой: %d", got)
	}
	if sub.Season != 2 || sub.Episode != 8 {
		t.Fatalf("позиция откатилась: S%02dE%02d", sub.Season, sub.Episode)
	}
	// Полный ответ снова — ничего нового.
	for i := 0; i < 3; i++ {
		if got := subsRun(c, all); got != 0 {
			t.Fatalf("повтор %d: объявлено %d", i, got)
		}
	}
	if sub.NewCount != 0 {
		t.Fatalf("счётчик новизны вырос без новых серий: %d", sub.NewCount)
	}
	// Девятая серия — одно объявление, повтор молчит.
	s9 := rutorItem{Title: "Дом Дракона / House of the Dragon [02x01-09 из 10] (2024) WEB-DL 1080p", Seed: 50}
	s9b := rutorItem{Title: "Дом Дракона / House of the Dragon [S02E09] (2024) WEB-DLRip", Seed: 10}
	if got := subsRun(c, append([]rutorItem{s9, s9b}, all...)); got != 1 {
		t.Fatalf("девятая серия не объявлена: %d", got)
	}
	if sub.NewCount != 1 || sub.Episode != 9 || !strings.Contains(sub.LastSeen, "02x01-09") {
		t.Fatalf("после девятой: счётчик %d, серия %d, находка %q", sub.NewCount, sub.Episode, sub.LastSeen)
	}
	if got := subsRun(c, append([]rutorItem{s9}, all...)); got != 0 {
		t.Fatalf("девятая объявлена повторно: %d", got)
	}
}

// Расписание TMDB отсекает серии, которых ещё нет в эфире (ошибка разбора), и
// молча чинит позицию, сдвинутую такой ошибкой прежде.
func TestSubsAirGuard(t *testing.T) {
	b := subAirBound{ok: true, season: 2, episode: 8, nextSeason: 2, nextEpisode: 9}
	for _, c := range []struct {
		s, e int
		want bool
	}{{2, 8, true}, {2, 9, true}, {2, 10, false}, {1, 10, true}, {3, 1, true}} {
		if got := b.plausible(c.s, c.e); got != c.want {
			t.Errorf("S%02dE%02d: %v, ждали %v", c.s, c.e, got, c.want)
		}
	}
	ended := subAirBound{ok: true, season: 2, episode: 8, ended: true}
	if ended.plausible(3, 1) {
		t.Error("у законченного сериала нового сезона не бывает")
	}

	useSubsStore(t)
	sub, _ := addSub("Дом Дракона", "")
	subsMu.Lock()
	sub.Season, sub.Episode = 2, 10 // сдвинуто ошибкой прежней версии
	sub.AirSeason, sub.AirEpisode, sub.AirChecked = 2, 8, time.Now()
	subsMu.Unlock()
	items := []rutorItem{{Title: "Дом Дракона / House of the Dragon [02x01-08 из 08] (2024)"}}
	if got := subsRun(&Comp{}, items); got != 0 {
		t.Fatalf("починка позиции объявила новизну: %d", got)
	}
	if sub.Episode != 8 {
		t.Fatalf("позиция не починена: E%02d", sub.Episode)
	}
}

// Выбранная озвучка: новой считается серия только в ней.
func TestSubsWaitForTheChosenDub(t *testing.T) {
	useSubsStore(t)
	sub, _ := addSub("Дом Дракона", "")
	c := &Comp{}
	subsRun(c, []rutorItem{{Title: "Дом Дракона [02x01-08 из 08] (2024) | LostFilm"}})
	if !setSubDub(sub.ID, "lostfilm") || sub.Dub != "LostFilm" {
		t.Fatalf("озвучка не запомнена: %q", sub.Dub)
	}
	if got := subsRun(c, []rutorItem{{Title: "Дом Дракона [02x01-09 из 10] (2024) | HDrezka Studio"}}); got != 0 {
		t.Fatalf("серия в чужой озвучке объявлена: %d", got)
	}
	if got := subsRun(c, []rutorItem{{Title: "Дом Дракона [02x01-09 из 10] (2024) | LostFilm"}}); got != 1 {
		t.Fatalf("серия в выбранной озвучке не объявлена: %d", got)
	}
}

func TestSubsAPIDub(t *testing.T) {
	useSubsStore(t)
	sub, _ := addSub("Дом Дракона", "")
	c := &Comp{subSearch: func(string) ([]rutorItem, error) { return nil, nil }}
	rec := httptest.NewRecorder()
	c.apiSubs(rec, httptest.NewRequest(http.MethodPost, "/api/subs", strings.NewReader(`{"action":"dub","id":"`+sub.ID+`","dub":"LostFilm"}`)))
	if rec.Code != http.StatusOK || sub.Dub != "LostFilm" {
		t.Fatalf("ответ %d %s, озвучка %q", rec.Code, rec.Body.String(), sub.Dub)
	}
	rec = httptest.NewRecorder()
	c.apiSubs(rec, httptest.NewRequest(http.MethodPost, "/api/subs", strings.NewReader(`{"action":"dub","id":"нет","dub":"x"}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("чужая подписка: %d", rec.Code)
	}
}

func TestNormTitleUppercaseYo(t *testing.T) {
	if normTitle("ЁЛКИ 2") != normTitle("елки 2") {
		t.Fatalf("«Ё» не приведена: %q против %q", normTitle("ЁЛКИ 2"), normTitle("елки 2"))
	}
}

func TestEpisodesBetween(t *testing.T) {
	for _, c := range []struct{ s0, e0, s1, e1, want int }{
		{2, 5, 2, 7, 2}, {2, 8, 3, 2, 2}, {2, 8, 3, 0, 1}, {1, 1, 1, 1, 1},
	} {
		if got := episodesBetween(c.s0, c.e0, c.s1, c.e1); got != c.want {
			t.Errorf("%v: %d", c, got)
		}
	}
}

// ---------- озвучка ----------

func TestDubsOf(t *testing.T) {
	cases := map[string][]string{
		"Дом Дракона / House of the Dragon [02x01-08 из 08] (2024) WEB-DL 1080p | LostFilm, HDrezka Studio": {"LostFilm", "HDrezka Studio"},
		"Тед Лассо (3 сезон) / 2023 / ПМ (HDRezka Studio, TVShows), СТ / WEB-DL (1080p)":                    {"HDrezka Studio", "TVShows"},
		"Рик и Морти / Rick and Morty [S07] (2023) WEB-DL 1080p | Сыендук, Кураж-Бамбей":                    {"Кураж-Бамбей"},
		"Сериал [S01] WEB-DL | NovaMedia":                        {"NovaMedia"},
		"Сериал [S01] WEB-DL | Amedia":                           {"Amedia"},
		"Фильм (2024) WEB-DL 1080p | Дубляж":                     {"Дубляж"},
		"Фильм / 2024 / ДБ / WEB-DL":                             {"Дубляж"},
		"Матрица / The Matrix (1999) BDRip 1080p | Кубик в Кубе": {"Кубик в Кубе"},
		"Сериал без озвучки (2024)":                              nil,
	}
	for title, want := range cases {
		got := dubsOf(title)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%q: %v, ждали %v", title, got, want)
		}
	}
	if !releaseHasDub("Сериал | LostFilm", "lostfilm") || releaseHasDub("Сериал | HDrezka", "LostFilm") {
		t.Error("releaseHasDub путает студии")
	}
	if !releaseHasDub("Сериал | Сыендук", "Сыендук") {
		t.Error("неизвестная студия не ищется по названию")
	}
}

func TestAudioTrackAndLaunchArgs(t *testing.T) {
	streams := []ffpStream{
		{Index: 0, CodecType: "video"},
		{Index: 1, CodecType: "audio", Tags: map[string]string{"title": "Дубляж"}},
		{Index: 2, CodecType: "audio", Tags: map[string]string{"title": "MVO LostFilm"}},
		{Index: 3, CodecType: "audio", Tags: map[string]string{"handler_name": "Original"}},
	}
	if n, label, ok := audioTrackFor(streams, "lostfilm"); !ok || n != 1 || label != "MVO LostFilm" {
		t.Fatalf("дорожка LostFilm: %d %q %v", n, label, ok)
	}
	probe := func(string, int) ([]ffpStream, error) { return streams, nil }
	d, args := planDubLaunch("vlc", "h", 3, "LostFilm", probe)
	if !d.Applied || len(args) != 1 || args[0] != "--audio-track=1" {
		t.Fatalf("VLC: %+v %v", d, args)
	}
	if _, args := planDubLaunch("mpv", "h", 3, "LostFilm", probe); len(args) != 1 || args[0] != "--aid=2" {
		t.Fatalf("mpv: %v", args)
	}
	if d, args := planDubLaunch("mpc", "h", 3, "LostFilm", probe); d.Applied || args != nil || d.Why == "" {
		t.Fatalf("MPC дорожку не выбирает: %+v %v", d, args)
	}
	if d, _ := planDubLaunch("vlc", "h", 3, "Гоблин", probe); d.Applied || !strings.Contains(d.Why, "нет дорожки") {
		t.Fatalf("нет такой дорожки: %+v", d)
	}
	failed := func(string, int) ([]ffpStream, error) { return nil, fmt.Errorf("нет ffprobe") }
	if d, args := planDubLaunch("vlc", "h", 3, "LostFilm", failed); d.Applied || args != nil {
		t.Fatalf("сбой ffprobe не должен мешать запуску: %+v", d)
	}
	if d, args := planDubLaunch("vlc", "h", 3, "", probe); d.Applied || args != nil || d.Why != "" {
		t.Fatalf("без выбора ничего не делается: %+v", d)
	}
}

func TestDubPrefsStore(t *testing.T) {
	useStorageDirs(t)
	loadDubs()
	if err := setDubPref("Дом Дракона", "lostfilm"); err != nil {
		t.Fatal(err)
	}
	if got := dubPref("ДОМ ДРАКОНА"); got != "LostFilm" {
		t.Fatalf("выбор не найден: %q", got)
	}
	loadDubs() // как после перезапуска
	if got := dubPref("Дом Дракона"); got != "LostFilm" {
		t.Fatalf("выбор не пережил перезапуск: %q", got)
	}
	rec := httptest.NewRecorder()
	(&Comp{}).apiDubs(rec, httptest.NewRequest(http.MethodPost, "/api/dubs", strings.NewReader(`{"series":"Дом Дракона","dub":""}`)))
	if rec.Code != http.StatusOK || dubPref("Дом Дракона") != "" {
		t.Fatalf("выбор не снят: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	(&Comp{}).apiDubs(rec, httptest.NewRequest(http.MethodGet, "/api/dubs", nil))
	if !strings.Contains(rec.Body.String(), "LostFilm") {
		t.Fatalf("список студий не отдан: %s", rec.Body.String())
	}
}

// ---------- усиление слабых раздач ----------

func TestBoostLink(t *testing.T) {
	link, n, err := boostLink("magnet:?xt=urn:btih:"+strings.Repeat("a", 40)+"&tr="+url.QueryEscape(boostTrackers[0]), "")
	if err != nil || n != len(boostTrackers)-1 || strings.Count(link, "&tr=") != len(boostTrackers) {
		t.Fatalf("трекеры: %v %d %s", err, n, link)
	}
	link, n, err = boostLink("", strings.Repeat("B", 40))
	if err != nil || !strings.HasPrefix(link, "magnet:?xt=urn:btih:"+strings.Repeat("b", 40)) || n != len(boostTrackers) {
		t.Fatalf("магнит из хеша: %v %s", err, link)
	}
	if _, _, err := boostLink("", "zzz"); err == nil {
		t.Fatal("мусор вместо хеша принят")
	}
}

func TestPlanBoost(t *testing.T) {
	cur := map[string]any{
		"DisableDHT": true, "DisablePEX": true, "DisableUTP": false, "RetrackersMode": float64(0),
		"ConnectionsLimit": float64(25), "CacheSize": float64(64 * mb), "ReaderReadAHead": float64(70),
		"ResponsiveMode": false, "DownloadRateLimit": float64(500), "DisableUpload": true,
		"TorrentsSavePath": "D:/cache",
	}
	p := planBoost(cur)
	if p.Sets["DisableDHT"] != false || p.Sets["DisablePEX"] != false || p.Sets["RetrackersMode"] != 1 ||
		p.Sets["ConnectionsLimit"] != 50 || p.Sets["ReaderReadAHead"] != 95 || p.Sets["ResponsiveMode"] != true {
		t.Fatalf("исправления: %+v", p.Sets)
	}
	if p.Sets["TorrentsSavePath"] != "D:/cache" || p.Sets["DownloadRateLimit"] != float64(500) || p.Sets["DisableUpload"] != true {
		t.Fatalf("чужие поля тронуты: %+v", p.Sets)
	}
	if len(p.Changes) != 7 || len(p.Notes) != 2 {
		t.Fatalf("изменения %v, заметки %v", p.Changes, p.Notes)
	}
	good := planBoost(map[string]any{"RetrackersMode": float64(1), "ConnectionsLimit": float64(60), "CacheSize": float64(512 * mb), "ReaderReadAHead": float64(95), "ResponsiveMode": true})
	if len(good.Changes) != 0 {
		t.Fatalf("исправные настройки тронуты: %v", good.Changes)
	}
}

// Ручка /api/boost: добавляет раздаче трекеры и, по просьбе, чинит настройки
// сервера — полным набором, с паролем профиля.
func TestApiBoostTalksToTheServer(t *testing.T) {
	var links []string
	var set map[string]any
	var user string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _, _ = r.BasicAuth()
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.URL.Path == "/torrents" && body["action"] == "add":
			links = append(links, fmt.Sprint(body["link"]))
			io.WriteString(w, `{}`)
		case r.URL.Path == "/settings" && body["action"] == "get":
			io.WriteString(w, `{"DisableDHT":true,"RetrackersMode":1,"ConnectionsLimit":60,"CacheSize":268435456,"ReaderReadAHead":95,"ResponsiveMode":true,"TorrentsSavePath":"x"}`)
		case r.URL.Path == "/settings" && body["action"] == "set":
			set, _ = body["sets"].(map[string]any)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCfg(&Config{Profiles: []*Profile{{ID: "a", URL: srv.URL, User: "u", Pass: "p"}}, ActiveProfileID: "a"})
	t.Cleanup(func() { setCfg(defaultConfig()) })

	rec := httptest.NewRecorder()
	(&Comp{}).apiBoost(rec, httptest.NewRequest(http.MethodPost, "/api/boost", strings.NewReader(`{"hash":"`+strings.Repeat("c", 40)+`","settings":true}`)))
	var resp struct {
		OK        bool     `json:"ok"`
		Trackers  int      `json:"trackers"`
		Changes   []string `json:"changes"`
		Restarted bool     `json:"restarted"`
	}
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK || !resp.OK || resp.Trackers != len(boostTrackers) || !resp.Restarted || len(resp.Changes) != 1 {
		t.Fatalf("ответ %d %s", rec.Code, rec.Body.String())
	}
	if len(links) != 2 || !strings.Contains(links[0], "&tr=") {
		t.Fatalf("раздача не добавлена заново с трекерами: %v", links)
	}
	if set == nil || set["DisableDHT"] != false || set["TorrentsSavePath"] != "x" {
		t.Fatalf("настройки ушли не полным набором: %+v", set)
	}
	if user != "u" {
		t.Fatalf("пароль профиля не передан: %q", user)
	}
	rec = httptest.NewRecorder()
	(&Comp{}).apiBoost(rec, httptest.NewRequest(http.MethodGet, "/api/boost", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET принят: %d", rec.Code)
	}
}

// Кнопка в Настройках оптимизирует сервер без раздачи, а dry только
// рассказывает, что поменялось бы: ни настройки, ни раздачи не трогаются.
func TestApiBoostDryAndSettingsOnly(t *testing.T) {
	var adds, sets int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.URL.Path == "/torrents" && body["action"] == "add":
			adds++
			io.WriteString(w, `{}`)
		case r.URL.Path == "/settings" && body["action"] == "get":
			io.WriteString(w, `{"DisableDHT":true,"ConnectionsLimit":25}`)
		case r.URL.Path == "/settings" && body["action"] == "set":
			sets++
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	setCfg(&Config{Profiles: []*Profile{{ID: "a", URL: srv.URL}}, ActiveProfileID: "a"})
	t.Cleanup(func() { setCfg(defaultConfig()) })

	call := func(body string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		(&Comp{}).apiBoost(rec, httptest.NewRequest(http.MethodPost, "/api/boost", strings.NewReader(body)))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, out := call(`{"dry":true}`)
	if ch, _ := out["changes"].([]any); code != http.StatusOK || out["dry"] != true || len(ch) < 2 || adds+sets != 0 {
		t.Fatalf("dry: %d %v, add=%d set=%d", code, out, adds, sets)
	}
	code, out = call(`{"settings":true}`)
	if code != http.StatusOK || out["restarted"] != true || sets != 1 || adds != 0 {
		t.Fatalf("только настройки: %d %v, add=%d set=%d", code, out, adds, sets)
	}
	if code, _ = call(`{}`); code != http.StatusBadRequest {
		t.Fatalf("пустой запрос принят: %d", code)
	}
}

// «Открыть папку» открывает папку файла задачи — демоном, а не адресом
// file:///, который браузер со страницы не открывает. Чужой путь в запросе не
// принимается, с телефона — тоже.
func TestDownloadRevealFolder(t *testing.T) {
	dir := t.TempDir()
	c := &Comp{dl: NewDLManager(dir)}
	c.dl.jobs["j1"] = &DLJob{ID: "j1", Path: dir + "/film.mkv", Status: "done"}
	var opened []string
	old := revealFolder
	revealFolder = func(p string) { opened = append(opened, p) }
	t.Cleanup(func() { revealFolder = old })

	rec := httptest.NewRecorder()
	c.apiDownload(rec, httptest.NewRequest(http.MethodPost, "/api/download?action=reveal&id=j1", nil))
	if rec.Code != http.StatusOK || len(opened) != 1 || opened[0] != dir {
		t.Fatalf("папка не открыта: %d %s %v", rec.Code, rec.Body.String(), opened)
	}
	rec = httptest.NewRecorder()
	c.apiDownload(rec, httptest.NewRequest(http.MethodPost, "/api/download?action=reveal&id=нет", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("неизвестная задача: %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/download?action=reveal&id=j1", nil)
	req = req.WithContext(context.WithValue(req.Context(), remoteCtxKey{}, true))
	rec = httptest.NewRecorder()
	c.apiDownload(rec, req)
	if rec.Code != http.StatusForbidden || len(opened) != 1 {
		t.Fatalf("с телефона открыло папку: %d %v", rec.Code, opened)
	}
}

// Озвучка, выбранная при подписке, стоит до первой проверки.
func TestSubsAddWithDub(t *testing.T) {
	useSubsStore(t)
	c := &Comp{subSearch: func(string) ([]rutorItem, error) { return nil, nil }}
	rec := httptest.NewRecorder()
	c.apiSubs(rec, httptest.NewRequest(http.MethodPost, "/api/subs", strings.NewReader(`{"action":"add","title":"Дом Дракона","dub":"lostfilm"}`)))
	var out struct {
		Sub subscription `json:"sub"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusOK || out.Sub.Dub != "LostFilm" {
		t.Fatalf("озвучка не задана при подписке: %d %s", rec.Code, rec.Body.String())
	}
}

// Запуск без явной озвучки находит выбор по названию раздачи.
func TestDubPrefByReleaseTitle(t *testing.T) {
	useStorageDirs(t)
	loadDubs()
	if err := setDubPref("Дом Дракона", "LostFilm"); err != nil {
		t.Fatal(err)
	}
	title := "Дом дракона / House of the Dragon / Сезон: 2 / Серии: 1-8 из 8 [2024, WEB-DL 1080p] | LostFilm — Сезон 2 · Серия 3"
	if got := dubPref(cleanSubQuery(title)); got != "LostFilm" {
		t.Fatalf("выбор не найден по раздаче: %q (запрос %q)", got, cleanSubQuery(title))
	}
}
