package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSelectedProviderIsolated(t *testing.T) {
	var kzHits, ruHits atomic.Int32
	now := time.Now().In(topZone)
	mon := []string{"", "Янв", "Фев", "Мар", "Апр", "Май", "Июн", "Июл", "Авг", "Сен", "Окт", "Ноя", "Дек"}[now.Month()]
	doc := strings.ReplaceAll(loadFixture(t, "rutor_top.html"), "20&nbsp;Сен&nbsp;26", fmt.Sprintf("%02d&nbsp;%s&nbsp;%02d", now.Day(), mon, now.Year()%100))
	ru := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ruHits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, doc)
	}))
	defer ru.Close()
	oldBase, oldMirrors := rutorBaseURL, rutorMirrorURLs
	oldKZ, oldCat, oldPop := top24KinozalSource, topcatKinozalSource, popularKinozalSource
	oldCfg := curCfg()
	if oldCfg == nil {
		oldCfg = defaultConfig()
	}
	reset := func() {
		resetRutorCache()
		torznabSearch.clear()
		for _, p := range []string{"rutor", "torznab", "kinozal"} {
			invalidateTop(p)
		}
	}
	reset()
	defer func() {
		rutorBaseURL, rutorMirrorURLs = oldBase, oldMirrors
		top24KinozalSource, topcatKinozalSource, popularKinozalSource = oldKZ, oldCat, oldPop
		setCfg(oldCfg)
		reset()
	}()
	rutorBaseURL, rutorMirrorURLs = ru.URL, nil
	kz := func(*Comp) ([]rutorItem, error) {
		kzHits.Add(1)
		return []rutorItem{{Title: "Кинозал", Link: "https://k/details.php?id=1"}}, nil
	}
	top24KinozalSource = kz
	topcatKinozalSource = func(c *Comp, _ int) ([]rutorItem, error) { return kz(c) }
	popularKinozalSource = func(c *Comp, _, _ int) ([]rutorItem, error) { return kz(c) }
	feed := feedStub(t)
	setCfg(&Config{TorznabSources: []TorznabSource{{Name: "Индексатор", URL: feed.URL, APIKey: "test"}}})
	c := &Comp{}
	get := func(fn http.HandlerFunc, url, want string) {
		t.Helper()
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest("GET", url, nil))
		var out struct {
			OK     bool
			Source string
			Items  []rutorItem
		}
		if json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.OK || out.Source != want || len(out.Items) == 0 {
			t.Fatalf("%s: %d, %.200s", url, rec.Code, rec.Body.String())
		}
		for _, it := range out.Items {
			if !strings.Contains(want, "+") && it.Origin != "" && it.Origin != want {
				t.Fatalf("чужая раздача: %+v", it)
			}
		}
	}
	get(c.apiTop24, "/api/top24", "rutor+indexers+kinozal")
	r0, k0 := ruHits.Load(), kzHits.Load()
	get(c.apiTop24, "/api/top24?provider=torznab", "indexers")
	get(c.apiPopular, "/api/popular?provider=torznab&cat=1", "indexers")
	get(c.apiTopcat, "/api/topcat?provider=torznab&cat=seriali", "indexers")
	if ruHits.Load() != r0 || kzHits.Load() != k0 {
		t.Fatal("Torznab опросил прямые источники")
	}
	get(c.apiTop24, "/api/top24?provider=kinozal", "kinozal")
	get(c.apiTopcat, "/api/topcat?provider=kinozal&cat=seriali", "kinozal")
	get(c.apiPopular, "/api/popular?provider=kinozal&page=1", "kinozal")
	if ruHits.Load() != r0 || kzHits.Load() != k0+3 {
		t.Fatal("Кинозал не изолирован")
	}
	get(c.apiTop24, "/api/top24?provider=rutor", "rutor")
	if ruHits.Load() == r0 || kzHits.Load() != k0+3 {
		t.Fatal("rutor не изолирован")
	}
	get(c.apiTop24, "/api/top24?provider=both", "rutor+indexers+kinozal")
	get(c.apiTop24, "/api/top24?provider=torznab", "indexers")
	get(c.apiTop24, "/api/top24?provider=kinozal", "kinozal")
	if kzHits.Load() != k0+3 {
		t.Fatal("потерян раздельный кэш")
	}
	invalidateTop("torznab")
	setCfg(&Config{RutorOff: true})
	for _, provider := range []string{"torznab", "rutor", "invalid"} {
		rec := httptest.NewRecorder()
		c.apiTop24(rec, httptest.NewRequest("GET", "/api/top24?provider="+provider, nil))
		if strings.Contains(rec.Body.String(), `"ok":true`) || strings.Contains(rec.Body.String(), "Кинозал") || (provider == "invalid" && rec.Code != 400) {
			t.Fatalf("%s: %s", provider, rec.Body.String())
		}
	}
	if kzHits.Load() != k0+3 {
		t.Fatal("подмена недоступного источника Кинозалом")
	}
}

func TestTorznabEmptyNoCrossSourceFallback(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `<rss><channel></channel></rss>`)
	}))
	defer srv.Close()
	old, oldTitles := curCfg(), trendTitles
	if old == nil {
		old = defaultConfig()
	}
	defer func() { setCfg(old); trendTitles = oldTitles }()
	trendTitles = func(context.Context) ([]string, error) {
		t.Error("лишний поиск по трендам")
		return nil, nil
	}
	setCfg(&Config{TMDBApiKey: "test", TorznabSources: []TorznabSource{{Name: "Пример", URL: srv.URL, APIKey: "test"}}})
	_, _, err := (&Comp{}).collectTop24("torznab", nil)
	if err == nil || !strings.Contains(err.Error(), "Torznab") || strings.Contains(err.Error(), "rutor") || calls.Load() != 2 {
		t.Fatalf("%v, запросов %d", err, calls.Load())
	}
}
