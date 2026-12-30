package main

// ТОП за последние сутки, без ограничения на число строк. Первая непустая
// страница доступна сразу. Остальные разделы дополняют тот же сбор в фоне.
import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var top24Cats = []int{1, 5, 4, 16, 7, 10, 12, 6}
var top24KinozalCats = []int{1002, 1001, 1003}
var torznabCatsTop = []string{"2000", "5000"}
var rutorMonths = map[string]time.Month{
	"янв": 1, "фев": 2, "мар": 3, "апр": 4, "май": 5, "мая": 5, "июн": 6,
	"июл": 7, "авг": 8, "сен": 9, "окт": 10, "ноя": 11, "дек": 12,
}

// Время без явного смещения на трекерах — московское.
var topZone = time.FixedZone("MSK", 3*60*60)

func inTopWindow(t, now time.Time) bool {
	return !t.IsZero() && !t.After(now) && t.After(now.Add(-24*time.Hour))
}

func rutorDate(s string) (time.Time, bool) {
	f := strings.Fields(strings.ReplaceAll(rutorSpaces.Replace(s), "\u00a0", " "))
	if len(f) != 3 {
		return time.Time{}, false
	}
	d, m, y := atoiSafe(f[0]), rutorMonths[strings.ToLower(f[1])], atoiSafe(f[2])
	if d < 1 || d > 31 || m == 0 || y < 0 {
		return time.Time{}, false
	}
	if y < 100 {
		y += 2000
	}
	dt := time.Date(y, m, d, 0, 0, 0, 0, topZone)
	return dt, dt.Day() == d
}

// Вчера допускается только в самом суточном блоке rutor: там границу
// определяет трекер. У обычных разделов нет ни часа, ни такой гарантии.
func freshDay(it rutorItem, now time.Time) bool { return rutorInWindow(it, now, true) }
func rutorInWindow(it rutorItem, now time.Time, dailyBlock bool) bool {
	d, ok := rutorDate(it.Date)
	if !ok {
		return false
	}
	now = now.In(topZone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, topZone)
	return d.Equal(today) || (dailyBlock && d.Equal(today.AddDate(0, 0, -1)))
}

func mergeTop(lists ...[]rutorItem) []rutorItem {
	seen := map[string]bool{}
	var out []rutorItem
	for _, l := range lists {
		for _, it := range l {
			k := strings.ToLower(it.Hash)
			if k == "" {
				k = it.Link
			}
			if k == "" {
				k = it.Title
			}
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, it)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seed > out[j].Seed })
	return out
}

const top24Wait = 8 * time.Second
const top24Grace = 2 * time.Second
const top24TrendWait = 12 * time.Second

// В тестах Кинозал заменяется локальным источником.
var top24KinozalSource func(*Comp) ([]rutorItem, error)

type topPage struct {
	source string
	items  []rutorItem
	err    error
	daily  bool
}

func (c *Comp) fetchTop24All() ([]rutorItem, string, error) { return c.collectTop24("both", nil) }

func (c *Comp) collectTop24(provider string, first func([]rutorItem, string)) ([]rutorItem, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), top24Wait)
	// После окончания сбора не оставляем фоновые разборы страниц rutor:
	// они ещё могли обновлять состояние зеркал уже после смены источника.
	var parsing sync.WaitGroup
	defer parsing.Wait()
	defer cancel()
	pages := make(chan topPage)
	pending := 0
	start := func(source string, daily bool, fetch func() ([]rutorItem, error)) {
		if provider != "both" && source != provider && !(provider == "torznab" && source == "indexers") {
			return
		}
		pending++
		if source == "rutor" {
			parsing.Add(1)
		}
		go func() {
			if source == "rutor" {
				defer parsing.Done()
			}
			rows, err := fetch()
			select {
			case pages <- topPage{source, rows, err, daily}:
			case <-ctx.Done():
			}
		}()
	}
	reasons := map[string]error{}
	if rutorEnabled() {
		// Сначала находим рабочий адрес, чтобы не перебирать зеркала восемь раз.
		start("rutor", true, func() ([]rutorItem, error) { return c.fetchRutorTopCtx(ctx) })
	} else {
		reasons["rutor"] = errors.New("rutor выключен")
	}
	if mock := top24KinozalSource; mock != nil {
		start("kinozal", false, func() ([]rutorItem, error) { return mock(c) })
	} else {
		for _, when := range []int{kzToday, kzYesterday} {
			for _, cat := range top24KinozalCats {
				start("kinozal", false, func() ([]rutorItem, error) {
					rows, err := c.fetchKinozalBrowseCtx(ctx, cat, when, 0)
					now := time.Now()
					return topFilter(rows, func(it rutorItem) bool { return inTopWindow(it.postedAt, now) }), err
				})
			}
		}
	}
	srcs := curCfg().TorznabSources
	if len(srcs) == 0 {
		reasons["indexers"] = errors.New("индексаторы не подключены (Настройки → Torznab, например JacRed)")
	}
	// Только две ленты на индексатор. Поиск по трендам TMDB (~40 запросов)
	// запускается не здесь, а ниже — лишь если вообще ничего не собралось:
	// обычный ТОП он тормозить и долбить индексатор не должен.
	for _, s := range srcs {
		for _, cat := range torznabCatsTop {
			start("indexers", false, func() ([]rutorItem, error) { return topFeed(ctx, s, cat, time.Now()) })
		}
	}
	var grace <-chan time.Time
	bySource := map[string][]rutorItem{}
collect:
	for pending > 0 {
		select {
		case <-ctx.Done():
			for _, s := range []string{"rutor", "kinozal", "indexers"} {
				if reasons[s] == nil {
					reasons[s] = errors.New(s + ": время ожидания истекло")
				}
			}
			break collect
		case <-grace:
			break collect
		case p := <-pages:
			pending--
			if p.daily && (p.err == nil || strings.Contains(p.err.Error(), "пустая страница")) {
				for _, cat := range top24Cats {
					start("rutor", false, func() ([]rutorItem, error) {
						return c.fetchRutorFromCtx(ctx, "/browse/0/"+itoa(cat)+"/0/0", func(doc string) []rutorItem { return parseRutorRowsCtx(ctx, doc, 0) })
					})
				}
			}
			if p.err != nil {
				reasons[p.source] = p.err
				continue
			}
			if p.source == "rutor" {
				now := time.Now()
				p.items = topFilter(p.items, func(it rutorItem) bool { return rutorInWindow(it, now, p.daily) })
			}
			if len(p.items) == 0 {
				continue
			}
			for _, it := range p.items {
				it.Origin = p.source
				bySource[p.source] = append(bySource[p.source], it)
			}
			if grace == nil {
				grace = time.After(top24Grace)
				if first != nil && pending > 0 {
					first(mergeTop(p.items), p.source)
				}
			}
		}
	}
	if len(bySource) == 0 {
		// Явный выбор ограничивает и резервные запросы, и сообщения об ошибках.
		switch provider {
		case "torznab":
			return nil, "", errors.New("Torznab: " + errText(reasons["indexers"], "нет свежих раздач в ленте за 24 часа. Попробуйте поиск по названию."))
		case "rutor":
			return nil, "", errors.New(errText(reasons["rutor"], "rutor: нет свежих раздач за 24 часа"))
		case "kinozal":
			return nil, "", errors.New(errText(reasons["kinozal"], "Кинозал: нет свежих раздач за 24 часа"))
		}
		// Последний резерв: индексатор, который не отдаёт ленту последних
		// без запроса (часть Jackett/Prowlarr), при недоступных rutor и
		// Кинозале иначе оставил бы ТОП пустым. Ищем тренды TMDB по
		// названиям, но с потолком времени: это спасение, а не основной путь.
		if len(srcs) > 0 && tmdbConfigured() {
			tctx, tcancel := context.WithTimeout(context.Background(), top24TrendWait)
			items, terr := c.top24FromTrends(tctx)
			tcancel()
			if terr == nil && len(items) > 0 {
				return items, "indexers", nil
			}
			if terr != nil {
				reasons["indexers"] = errors.New(errText(reasons["indexers"], "в лентах нет свежих раздач") + "; поиск по трендам: " + terr.Error())
			}
		}
		return nil, "", errors.New(strings.Join([]string{errText(reasons["rutor"], "rutor пуст"), errText(reasons["kinozal"], "кинозал пуст"), errText(reasons["indexers"], "в лентах нет свежих раздач")}, "; "))
	}
	var sources []string
	for _, s := range []string{"rutor", "indexers", "kinozal"} {
		if len(bySource[s]) > 0 {
			sources = append(sources, s)
		}
	}
	withMagnet := mergeTop(bySource["rutor"], bySource["indexers"])
	return mergeTop(withMagnet, dropSameRelease(bySource["kinozal"], withMagnet)), strings.Join(sources, "+"), nil
}

func topFilter(rows []rutorItem, keep func(rutorItem) bool) []rutorItem {
	var out []rutorItem
	for _, it := range rows {
		if keep(it) {
			out = append(out, it)
		}
	}
	return out
}

func topFeed(ctx context.Context, s TorznabSource, cat string, now time.Time) ([]rutorItem, error) {
	items, err := fetchTorznabCtx(ctx, s.URL, s.APIKey, "", cat, 0)
	if err != nil {
		return nil, errors.New(s.Name + ": " + err.Error())
	}
	return topFilter(items, func(it rutorItem) bool { return freshIndexItem(it, now) }), nil
}

// dropSameRelease убирает из items раздачи, которые уже есть в other с
// магнитом: то же название и год, размер в пределах 3 %.
func dropSameRelease(items, other []rutorItem) []rutorItem {
	type key struct {
		name, year string
		size       float64
	}
	known := make([]key, 0, len(other))
	for _, it := range other {
		if it.Magnet == "" && it.Hash == "" {
			continue
		}
		name, year := releaseNameYear(it.Title)
		known = append(known, key{name, year, sizeBytes(it.Size)})
	}
	if len(known) == 0 {
		return items
	}
	out := items[:0:0]
	for _, it := range items {
		n, year := releaseNameYear(it.Title)
		sz := sizeBytes(it.Size)
		dup := false
		for _, k := range known {
			if k.name == "" || k.name != n || k.year != year || sz <= 0 || k.size <= 0 {
				continue
			}
			d := (k.size - sz) / sz
			if d < 0 {
				d = -d
			}
			if d <= 0.03 {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, it)
		}
	}
	return out
}

func releaseNameYear(title string) (name, year string) {
	_, year = kinozalTitleParts(title)
	name = title
	if i := strings.IndexAny(name, "/([|"); i >= 0 {
		name = name[:i]
	}
	return normTitle(name), year
}
func errText(err error, empty string) string {
	if err != nil {
		return err.Error()
	}
	return empty
}

func torznabDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, topZone); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Для проверки отдельной ленты с заданным моментом отсечения.
func (c *Comp) top24FromFeeds(now time.Time) ([]rutorItem, error) {
	var lists [][]rutorItem
	var lastErr error
	for _, s := range curCfg().TorznabSources {
		for _, cat := range torznabCatsTop {
			rows, err := topFeed(context.Background(), s, cat, now)
			if err != nil {
				lastErr = err
				continue
			}
			lists = append(lists, rows)
		}
	}
	if rows := mergeTop(lists...); len(rows) > 0 {
		return rows, nil
	}
	if lastErr == nil {
		lastErr = errors.New("в ленте нет свежих раздач")
	}
	return nil, lastErr
}

func bestDailyRelease(items []rutorItem, title string, now time.Time) int {
	best := -1
	for i, it := range items {
		if !freshIndexItem(it, now) || !matchSub(it.Title, title) {
			continue
		}
		if best < 0 || it.Seed > items[best].Seed {
			best = i
		}
	}
	return best
}

func freshIndexItem(it rutorItem, now time.Time) bool {
	t, ok := torznabDate(it.Date)
	return ok && inTopWindow(t, now)
}

// trendTitles — названия трендов TMDB за день (фильмы и сериалы, ~40).
// Переменная, а не прямой вызов: тест подменяет источник, в сеть не ходит.
var trendTitles = fetchTrendTitles

func fetchTrendTitles(ctx context.Context) ([]string, error) {
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		titles []string
	)
	for _, kind := range []string{"movie", "tv"} {
		wg.Add(1)
		go func(kind string) {
			defer wg.Done()
			u, _ := discoverURL(kind, "", "any", "trending_day", 1)
			body, err := discoverFetchCtx(ctx, u)
			if err != nil {
				return
			}
			items, _, err := parseDiscover(body, kind, "any", "trending_day")
			if err != nil {
				return
			}
			mu.Lock()
			for _, it := range items {
				titles = append(titles, it.Title)
			}
			mu.Unlock()
		}(kind)
	}
	wg.Wait()
	if len(titles) == 0 {
		return nil, errors.New("TMDB не ответил")
	}
	return titles, nil
}

// top24FromTrends — резервный ТОП: тренды TMDB за день, найденные через
// индексаторы поиском по названию. Сначала проверяется дата публикации
// (окно 24 часа), затем сравниваются сиды: тренд дня сам по себе ничего
// не говорит о возрасте раздачи.
func (c *Comp) top24FromTrends(ctx context.Context) ([]rutorItem, error) {
	titles, err := trendTitles(ctx)
	if err != nil {
		return nil, err
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		out  []rutorItem
		seen = map[string]bool{}
	)
	lanes := make(chan struct{}, 4)
	for _, t := range titles {
		key := strings.ToLower(strings.TrimSpace(t))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		wg.Add(1)
		go func(t string) {
			defer wg.Done()
			select {
			case lanes <- struct{}{}:
				defer func() { <-lanes }()
			case <-ctx.Done():
				return
			}
			res, err := c.torznabSearchAllCtx(ctx, t, "", 0)
			if err != nil {
				return
			}
			if best := bestDailyRelease(res.Items, t, time.Now()); best >= 0 {
				mu.Lock()
				out = append(out, res.Items[best])
				mu.Unlock()
			}
		}(t)
	}
	wg.Wait()
	if len(out) == 0 {
		return nil, errors.New("индексаторы ничего свежего по трендам не нашли")
	}
	return mergeTop(out), nil
}
