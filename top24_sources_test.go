package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// feedStub — индексатор, который отвечает и на пустой запрос (лента последних
// раздач): одна свежая раздача, одна старая.
func feedStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fresh := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC1123Z)
		old := time.Now().Add(-10 * 24 * time.Hour).UTC().Format(time.RFC1123Z)
		cat := r.URL.Query().Get("cat")
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>`+
			`<item><title>Свежий %[1]s</title><link>magnet:?xt=urn:btih:%[2]s</link><pubDate>%[3]s</pubDate>`+
			`<torznab:attr name="seeders" value="40"/><torznab:attr name="peers" value="5"/><torznab:attr name="infohash" value="%[2]s"/></item>`+
			`<item><title>Старый %[1]s</title><link>magnet:?xt=urn:btih:%[4]s</link><pubDate>%[5]s</pubDate>`+
			`<torznab:attr name="seeders" value="900"/><torznab:attr name="infohash" value="%[4]s"/></item>`+
			`</channel></rss>`, cat, strings.Repeat(cat[:1], 40), fresh, strings.Repeat("e", 40), old)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ТОП суток не зависит от rutor: при выключенном rutor и подключённом
// индексаторе он собирается из ленты индексатора, старые раздачи отсеиваются.
func TestTop24WorksWithoutRutor(t *testing.T) {
	srv := feedStub(t)
	setCfg(&Config{RutorOff: true, TorznabSources: []TorznabSource{{Name: "Лента", URL: srv.URL, APIKey: "K"}}})
	t.Cleanup(func() { setCfg(defaultConfig()) })
	items, source, err := (&Comp{}).fetchTop24All()
	if err != nil {
		t.Fatalf("ТОП без rutor не собрался: %v", err)
	}
	if source != "indexers" {
		t.Errorf("источник %q, ожидали indexers", source)
	}
	if len(items) != 2 { // по одной свежей на категорию 2000 и 5000
		t.Fatalf("ожидали 2 свежие раздачи, получили %d: %+v", len(items), items)
	}
	for _, it := range items {
		if strings.HasPrefix(it.Title, "Старый") {
			t.Errorf("старая раздача попала в ТОП суток: %q", it.Title)
		}
	}
}

func TestTop24NothingAvailable(t *testing.T) {
	setCfg(&Config{RutorOff: true})
	t.Cleanup(func() { setCfg(defaultConfig()) })
	_, _, err := (&Comp{}).fetchTop24All()
	if err == nil || !strings.Contains(err.Error(), "rutor выключен") || !strings.Contains(err.Error(), "индексаторы не подключены") {
		t.Fatalf("ошибка должна называть обе причины: %v", err)
	}
}

func TestTorznabDate(t *testing.T) {
	for in, want := range map[string]bool{
		"Mon, 02 Jan 2006 15:04:05 +0000": true,
		"2026-10-07T12:00:00Z":            true,
		"2026-10-07 12:00:00":             true,
		"":                                false,
		"вчера":                           false,
	} {
		if _, ok := torznabDate(in); ok != want {
			t.Errorf("torznabDate(%q)=%v", in, ok)
		}
	}
}

// Выключенный rutor не опрашивается ни одной ручкой, а «Популярное» уходит в
// индексаторы.
func TestRutorOffGatesAndPopularFallsBack(t *testing.T) {
	srv := feedStub(t)
	setCfg(&Config{RutorOff: true, TorznabSources: []TorznabSource{{Name: "Лента", URL: srv.URL, APIKey: "K"}}})
	t.Cleanup(func() { setCfg(defaultConfig()) })
	c := &Comp{}
	if _, err := c.rutorSearch("matrix", 0, 0); err != errRutorOff {
		t.Errorf("поиск rutor при выключенном: %v", err)
	}
	if _, err := c.fetchRutorFrom("/top/1", nil); err != errRutorOff {
		t.Errorf("fetchRutorFrom при выключенном: %v", err)
	}
	rec := httptest.NewRecorder()
	c.apiPopular(rec, httptest.NewRequest("GET", "/api/popular?cat=1", nil))
	var out struct {
		OK     bool        `json:"ok"`
		Source string      `json:"source"`
		Items  []rutorItem `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.OK || out.Source != "indexers" || len(out.Items) == 0 {
		t.Fatalf("популярное через индексаторы: код %d, %s", rec.Code, rec.Body.String())
	}
	if out.Items[0].Seed < out.Items[len(out.Items)-1].Seed {
		t.Error("популярное не отсортировано по сидам")
	}
	rec = httptest.NewRecorder()
	c.apiRutorSettings(rec, httptest.NewRequest("GET", "/api/rutor/settings", nil))
	if !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Errorf("настройка rutor: %s", rec.Body.String())
	}
}

func TestTorznabCatForRutor(t *testing.T) {
	if torznabCatForRutor(1) != "2000" || torznabCatForRutor(4) != "5000" || torznabCatForRutor(0) != "" {
		t.Error("соответствие категорий rutor и Torznab нарушено")
	}
}

// Когда rutor уже отдал свежие раздачи, мёртвые зеркала Кинозала не держат
// ТОП-24 дольше короткого окна ожидания (2 с).
func TestTop24DoesNotStallOnSlowKinozal(t *testing.T) {
	// Проверяем ожидание, а не возраст сохранённой HTML-страницы.
	now := time.Now().In(topZone)
	month := []string{"", "Янв", "Фев", "Мар", "Апр", "Май", "Июн", "Июл", "Авг", "Сен", "Окт", "Ноя", "Дек"}[now.Month()]
	today := fmt.Sprintf("%02d&nbsp;%s&nbsp;%02d", now.Day(), month, now.Year()%100)
	doc := strings.ReplaceAll(loadFixture(t, "rutor_top.html"), "20&nbsp;Сен&nbsp;26", today)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, doc)
	}))
	defer srv.Close()

	oldBase, oldMirrors := rutorBaseURL, rutorMirrorURLs
	rutorBaseURL, rutorMirrorURLs = srv.URL, nil
	t.Cleanup(func() {
		rutorBaseURL, rutorMirrorURLs = oldBase, oldMirrors
		resetRutorCache()
	})
	resetRutorCache()
	setCfg(defaultConfig())
	t.Cleanup(func() { setCfg(defaultConfig()) })

	kzDone := make(chan struct{})
	defer close(kzDone)
	savedKZ := top24KinozalSource
	t.Cleanup(func() { top24KinozalSource = savedKZ })
	top24KinozalSource = func(*Comp) ([]rutorItem, error) {
		select {
		case <-time.After(10 * time.Second):
		case <-kzDone:
		}
		return nil, fmt.Errorf("slow kz")
	}

	start := time.Now()
	items, src, err := (&Comp{}).fetchTop24All()
	elapsed := time.Since(start)
	if err != nil || src != "rutor" || len(items) == 0 {
		t.Fatalf("ожидали ТОП от rutor: err=%v src=%q len=%d", err, src, len(items))
	}
	if elapsed >= 4*time.Second {
		t.Fatalf("ТОП ждал медленный Кинозал слишком долго: %v", elapsed)
	}
}

// apiTop24 не должен кэшироваться на стороне браузера (Cache-Control: no-store),
// параллельные запросы сливаются в один, а ?refresh=1 принудительно обновляет кэш.
func TestTop24ApiNoStoreAndRefresh(t *testing.T) {
	setCfg(&Config{RutorOff: true})
	t.Cleanup(func() { setCfg(defaultConfig()) })
	topMu.Lock()
	topItem.items = nil
	topItem.t = time.Time{}
	topItem.fetchedAt = time.Time{}
	topMu.Unlock()

	var hits atomic.Int32
	savedKZ := top24KinozalSource
	t.Cleanup(func() { top24KinozalSource = savedKZ })
	top24KinozalSource = func(*Comp) ([]rutorItem, error) {
		n := hits.Add(1)
		time.Sleep(40 * time.Millisecond)
		return []rutorItem{{Title: fmt.Sprintf("Film %d", n), Seed: int(n), Link: "https://k/details.php?id=1"}}, nil
	}

	c := &Comp{}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.preloadTop24()
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("параллельные запросы прогрева должны слиться в 1, было %d", got)
	}

	rec := httptest.NewRecorder()
	c.apiTop24(rec, httptest.NewRequest("GET", "/api/top24", nil))
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control=%q, ожидался no-store", rec.Header().Get("Cache-Control"))
	}
	if hits.Load() != 1 {
		t.Errorf("обычный запрос должен брать кэш прогрева, hits=%d", hits.Load())
	}

	rec2 := httptest.NewRecorder()
	c.apiTop24(rec2, httptest.NewRequest("GET", "/api/top24?refresh=1", nil))
	if hits.Load() != 2 || !strings.Contains(rec2.Body.String(), "Film 2") {
		t.Errorf("refresh=1 не обновил кэш: hits=%d body=%s", hits.Load(), rec2.Body.String())
	}
}

// После успеха зеркала последующие запросы rutor сразу идут к нему,
// а при отказе этого зеркала возвращаются к перебору остальных.
func TestRutorRemembersWorkingMirror(t *testing.T) {
	doc := loadFixture(t, "rutor_top.html")
	var brokenHits, mirrorHits atomic.Int32
	var failMirror atomic.Bool
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		brokenHits.Add(1)
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer broken.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorHits.Add(1)
		if failMirror.Load() {
			http.Error(w, "mirror down", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, doc)
	}))
	defer mirror.Close()

	oldBase, oldMirrors := rutorBaseURL, rutorMirrorURLs
	rutorBaseURL, rutorMirrorURLs = broken.URL, []string{mirror.URL}
	t.Cleanup(func() {
		rutorBaseURL, rutorMirrorURLs = oldBase, oldMirrors
		resetRutorCache()
	})
	resetRutorCache()
	setCfg(defaultConfig())
	t.Cleanup(func() { setCfg(defaultConfig()) })

	c := &Comp{}
	if _, err := c.fetchRutorTop(); err != nil {
		t.Fatalf("первый запрос: %v", err)
	}
	if brokenHits.Load() != 1 || mirrorHits.Load() != 1 {
		t.Fatalf("ожидали 1+1, получили broken=%d mirror=%d", brokenHits.Load(), mirrorHits.Load())
	}
	// Второй запрос должен сразу пойти в запомненное зеркало, минуя broken.
	if _, err := c.fetchRutorTop(); err != nil {
		t.Fatalf("второй запрос: %v", err)
	}
	if brokenHits.Load() != 1 || mirrorHits.Load() != 2 {
		t.Fatalf("должно запомниться рабочее зеркало: broken=%d mirror=%d", brokenHits.Load(), mirrorHits.Load())
	}
	// При отказе запомненного зеркала оно забывается и снова пробуется основной адрес.
	failMirror.Store(true)
	if _, err := c.fetchRutorTop(); err == nil {
		t.Fatal("ожидали ошибку при отказе всех адресов")
	}
	if got := getRutorGood(); got != "" {
		t.Fatalf("отказавшее зеркало должно забываться, осталось %q", got)
	}
}

// Резерв по трендам: лента индексатора пуста (индексатор не отдаёт последние
// без запроса), rutor выключен, Кинозал недоступен (mock из TestMain) — ТОП
// собирается поиском по названиям трендов TMDB, свежая раздача проходит,
// старая по тому же названию отсеивается окном 24 часа.
func TestTop24TrendFallbackWhenNothingElse(t *testing.T) {
	var titleSearches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		if r.URL.Query().Get("q") == "" { // лента последних — пустая
			_, _ = fmt.Fprint(w, `<?xml version="1.0"?><rss><channel></channel></rss>`)
			return
		}
		titleSearches.Add(1)
		fresh := time.Now().Add(-time.Hour).UTC().Format(time.RFC1123Z)
		old := time.Now().Add(-3 * 24 * time.Hour).UTC().Format(time.RFC1123Z)
		_, _ = fmt.Fprintf(w, `<?xml version="1.0"?><rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>`+
			`<item><title>Трендовый фильм (2026) WEB-DL</title><link>magnet:?xt=urn:btih:%[1]s</link><pubDate>%[2]s</pubDate>`+
			`<torznab:attr name="seeders" value="30"/><torznab:attr name="infohash" value="%[1]s"/></item>`+
			`<item><title>Трендовый фильм (2026) CAM</title><link>magnet:?xt=urn:btih:%[3]s</link><pubDate>%[4]s</pubDate>`+
			`<torznab:attr name="seeders" value="900"/><torznab:attr name="infohash" value="%[3]s"/></item>`+
			`</channel></rss>`, strings.Repeat("a", 40), fresh, strings.Repeat("b", 40), old)
	}))
	t.Cleanup(srv.Close)
	savedTitles := trendTitles
	t.Cleanup(func() { trendTitles = savedTitles })
	trendTitles = func(ctx context.Context) ([]string, error) { return []string{"Трендовый фильм"}, nil }
	setCfg(&Config{RutorOff: true, TMDBApiKey: "K", TorznabSources: []TorznabSource{{Name: "Запросный", URL: srv.URL, APIKey: "K"}}})
	t.Cleanup(func() { setCfg(defaultConfig()) })
	items, source, err := (&Comp{}).fetchTop24All()
	if err != nil {
		t.Fatalf("резерв по трендам не собрал ТОП: %v", err)
	}
	if source != "indexers" || len(items) != 1 || !strings.Contains(items[0].Title, "WEB-DL") {
		t.Fatalf("источник %q, раздачи %+v", source, items)
	}
	if titleSearches.Load() == 0 {
		t.Fatal("поиск по названию не запускался")
	}
}
