package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Статическая HTML-страница не должна проходить как сегодняшний ТОП,
// даже если заголовок блока говорит «за 24 часа».
func TestTop24RejectsStaleMirror(t *testing.T) {
	doc := strings.NewReplacer("20&nbsp;Сен&nbsp;26", "20&nbsp;Сен&nbsp;01", "19&nbsp;Сен&nbsp;26", "19&nbsp;Сен&nbsp;01").Replace(loadFixture(t, "rutor_top.html"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, doc)
	}))
	defer srv.Close()
	base, mirrors := rutorBaseURL, rutorMirrorURLs
	rutorBaseURL, rutorMirrorURLs = srv.URL, nil
	resetRutorCache()
	defer func() { rutorBaseURL, rutorMirrorURLs = base, mirrors; resetRutorCache() }()
	setCfg(defaultConfig())
	items, _, err := (&Comp{}).fetchTop24All()
	if err == nil || len(items) != 0 {
		t.Fatalf("из архива прошло %d раздач, ошибка: %v", len(items), err)
	}
}

func TestTop24RejectsTomorrow(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, topZone)
	if freshDay(rutorItem{Date: "01 Янв 27"}, now) {
		t.Error("прошла завтрашняя дата")
	}
}

func TestTop24KinozalClocks(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, topZone)
	for row, want := range map[string]bool{
		"вчера в 11:59": false, "вчера в 12:00": false, "вчера в 12:01": true,
		"сегодня в 12:00": true, "сегодня в 12:01": false, "31.10.2026 в 14:00": true,
		"31.10.2026 в 04:00": false, "сегодня в 33:90": false, "": false,
	} {
		it := parseKinozalRowAt(row, "", now)
		if inTopWindow(it.postedAt, now) != want {
			t.Errorf("дата %q: %v", row, it.postedAt)
		}
	}
}

func TestTop24RutorCalendar(t *testing.T) {
	now := time.Date(2026, 12, 31, 21, 1, 0, 0, time.UTC) // 1 января по Москве
	for date, expected := range map[string][2]bool{
		"01 Янв 27": {true, true}, "31 Дек 26": {true, false}, "30 Дек 26": {}, "02 Янв 27": {}, "": {},
	} {
		it := rutorItem{Date: date}
		if freshDay(it, now) != expected[0] || rutorInWindow(it, now, false) != expected[1] {
			t.Errorf("дата %q", date)
		}
	}
	if _, ok := rutorDate("31 Фев 26"); ok {
		t.Error("некорректная дата")
	}
}

func TestTop24TrendsChooseFreshBeforeSeeds(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	items := []rutorItem{
		{Title: "Фильм (2021)", Date: "2021-12-31T14:00:00Z", Seed: 900},
		{Title: "Фильм", Seed: 800},
		{Title: "Фильм", Date: "2026-12-31T15:01:00+03:00", Seed: 700},
		{Title: "Другое", Date: "2026-12-31T11:00:00Z", Seed: 600},
		{Title: "Фильм (2021)", Date: "2026-12-31T14:30:00+03:00", Seed: 15},
		{Title: "Фильм", Date: "2026-12-31T10:00:00Z", Seed: 6},
	}
	if i := bestDailyRelease(items, "Фильм", now); i != 4 {
		t.Errorf("выбрана раздача %d", i)
	}
	if i := bestDailyRelease(items[:4], "Фильм", now); i != -1 {
		t.Errorf("нет свежих совпадений, выбрана раздача %d", i)
	}
}

func TestTop24TorznabTimeZones(t *testing.T) {
	want := time.Date(2026, 12, 31, 11, 0, 0, 0, time.UTC)
	for _, raw := range []string{"2026-12-31 14:00:00", "2026-12-31T14:00:00", "2026-12-31T13:00:00+02:00", "2026-12-31T11:00:00Z", "Thu, 31 Dec 2026 14:00:00 +0300"} {
		if got, ok := torznabDate(raw); !ok || !got.Equal(want) {
			t.Errorf("%q: получено %v, нужно %v", raw, got, want)
		}
	}
}

func TestTop24FeedWindow(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, `<rss><channel>`)
		for i, age := range []time.Duration{time.Hour, 25 * time.Hour, -time.Hour, 24 * time.Hour} {
			fmt.Fprintf(w, `<item><title>Film %d</title><link>magnet:?xt=urn:btih:%040d</link><pubDate>%s</pubDate></item>`, i, i+1, now.Add(-age).Format(time.RFC1123Z))
		}
		fmt.Fprint(w, `</channel></rss>`)
	}))
	defer srv.Close()
	setCfg(&Config{TorznabSources: []TorznabSource{{Name: "Feed", URL: srv.URL, APIKey: "test"}}})
	defer setCfg(defaultConfig())
	items, err := (&Comp{}).top24FromFeeds(now)
	if err != nil || len(items) != 1 || items[0].Title != "Film 0" {
		t.Fatalf("вместо одной свежей раздачи получено %d, ошибка: %v", len(items), err)
	}
}
