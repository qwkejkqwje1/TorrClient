package main

// ТОП за сутки без потолка в тридцать строк.
//
// Блок «Топ торренты за последние 24 часа» на rutor — ровно тридцать раздач, и
// после фильтра качества от них оставалось два десятка. Поэтому к блоку
// добавляются все раздачи видеоразделов, вышедшие за сутки (первая страница
// каждого раздела по дате), — и всё вместе сортируется по сидам.
//
// Если rutor не отвечает вовсе, ТОП не ломается: свежие раздачи видеоразделов
// Кинозала за сегодня и вчера (по сидам) приходят и без него, а названия,
// которые сейчас смотрят (тренды TMDB за день), ищутся через подключённые
// индексаторы (JacRed, Jackett), и от каждого берётся лучшая раздача.

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

// top24Cats — видеоразделы rutor: фильмы, сериалы, мультфильмы, аниме,
// научно-популярное и телевизор.
var top24Cats = []int{1, 5, 4, 16, 7, 10, 12, 6}

var rutorMonths = map[string]time.Month{
	"янв": 1, "фев": 2, "мар": 3, "апр": 4, "май": 5, "мая": 5, "июн": 6,
	"июл": 7, "авг": 8, "сен": 9, "окт": 10, "ноя": 11, "дек": 12,
}

// Для трекеров без зоны считаем время московским, независимо от часов
// компьютера с демоном. Индексаторы с часовым поясом сравниваем по моменту.
var topZone = time.FixedZone("MSK", 3*60*60)

func inTopWindow(t, now time.Time) bool {
	return !t.IsZero() && !t.After(now) && t.After(now.Add(-24*time.Hour))
}

// rutorDate читает дату вида «07 Окт 26».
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
func freshDay(it rutorItem, now time.Time) bool {
	return rutorInWindow(it, now, true)
}

func rutorInWindow(it rutorItem, now time.Time, dailyBlock bool) bool {
	d, ok := rutorDate(it.Date)
	if !ok {
		return false
	}
	now = now.In(topZone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, topZone)
	return d.Equal(today) || (dailyBlock && d.Equal(today.AddDate(0, 0, -1)))
}

// mergeTop сводит выдачи без повторов и сортирует по сидам.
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

// top24Wait — сколько ждать индексаторы: поиск по сорока названиям через
// JacRed или Jackett бывает долгим, а ТОП не должен висеть из-за одного
// медленного источника.
const top24Wait = 20 * time.Second

type topPart struct {
	items []rutorItem
	err   error
}

// top24KinozalSource — ТОП суток с Кинозала. Переменная, а не прямой вызов:
// проверка ТОПа не должна ходить в сеть, и тест подменяет источник.
var top24KinozalSource = func(c *Comp) ([]rutorItem, error) { return c.top24FromKinozal() }

// fetchTop24All собирает ТОП суток из всех доступных источников разом: rutor
// (если не выключен), Кинозал (встроен, ключей не нужно) и индексаторы
// (JacRed, Jackett, Prowlarr). Ни один из них не обязателен — хватает любого.
//
// Прежде ТОП держался на rutor: без него оставались только индексаторы, а их
// у большинства нет, — и ТОП не собирался вовсе. Кинозал отвечает и тогда,
// когда rutor закрыт. source — источники через «+»: «rutor», «kinozal»,
// «indexers», «rutor+kinozal» и т. д.
func (c *Comp) fetchTop24All() ([]rutorItem, string, error) {
	rch := make(chan topPart, 1)
	kch := make(chan topPart, 1)
	ich := make(chan topPart, 1)
	useRutor := rutorEnabled()
	useIdx := len(curCfg().TorznabSources) > 0
	if useRutor {
		go func() {
			items, err := c.top24FromRutor()
			rch <- topPart{items, err}
		}()
	}
	go func() {
		items, err := top24KinozalSource(c)
		kch <- topPart{items, err}
	}()
	if useIdx {
		go func() {
			items, err := c.top24FromIndexers()
			ich <- topPart{items, err}
		}()
	}
	var (
		rut, kz, idx        topPart
		rchCh, kchCh, ichCh = rch, kch, ich
	)
	if !useRutor {
		rut.err = errRutorOff
		rchCh = nil
	}
	if !useIdx {
		idx.err = errors.New("индексаторы не подключены (Настройки → Torznab, например JacRed)")
		ichCh = nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), top24Wait)
	defer cancel()
	var graceCh <-chan time.Time

	for rchCh != nil || kchCh != nil || ichCh != nil {
		select {
		case rut = <-rchCh:
			rchCh = nil
			// Если rutor уже вернул раздачи, даём Кинозалу и индексаторам
			// короткое окно (2 с) на дополнение, чтобы мёртвые зеркала не
			// задерживали показ ТОП-24 на 10–20 секунд.
			if rut.err == nil && len(rut.items) > 0 && graceCh == nil && (kchCh != nil || ichCh != nil) {
				t := time.NewTimer(2 * time.Second)
				defer t.Stop()
				graceCh = t.C
			}
		case kz = <-kchCh:
			kchCh = nil
		case idx = <-ichCh:
			ichCh = nil
		case <-graceCh:
			if kchCh != nil {
				kz.err = errors.New("кинозал не успел дополнить ТОП")
				kchCh = nil
			}
			if ichCh != nil {
				idx.err = errors.New("индексаторы не успели дополнить ТОП")
				ichCh = nil
			}
		case <-ctx.Done():
			if rchCh != nil {
				rut.err = errors.New("rutor не ответил вовремя")
				rchCh = nil
			}
			if kchCh != nil {
				kz.err = errors.New("кинозал не ответил вовремя")
				kchCh = nil
			}
			if ichCh != nil {
				idx.err = errors.New("индексаторы не ответили вовремя")
				ichCh = nil
			}
		}
	}
	var (
		lists   [][]rutorItem
		sources []string
	)
	if rut.err == nil && len(rut.items) > 0 {
		lists, sources = append(lists, rut.items), append(sources, "rutor")
	}
	if idx.err == nil && len(idx.items) > 0 {
		lists, sources = append(lists, idx.items), append(sources, "indexers")
	}
	if kz.err == nil && len(kz.items) > 0 {
		// Раздача Кинозала без магнита, а та же раздача с rutor или из
		// индексатора запускается сразу: повтор с Кинозала не нужен.
		var withMagnet []rutorItem
		for _, l := range lists {
			withMagnet = append(withMagnet, l...)
		}
		if items := dropSameRelease(kz.items, withMagnet); len(items) > 0 {
			lists = append(lists, items)
		}
		sources = append(sources, "kinozal")
	}
	if len(lists) > 0 {
		return mergeTop(lists...), strings.Join(sources, "+"), nil
	}
	var why []string
	if useRutor {
		why = append(why, errText(rut.err, "rutor пуст"))
	} else {
		why = append(why, "rutor выключен")
	}
	why = append(why, errText(kz.err, "кинозал пуст"))
	why = append(why, errText(idx.err, "индексаторы ничего не нашли"))
	return nil, "", errors.New(strings.Join(why, "; "))
}

// top24KinozalCats — видеоразделы Кинозала для ТОПа суток: все фильмы, все
// сериалы, все мультфильмы (аниме лежит внутри мультфильмов).
var top24KinozalCats = []int{1002, 1001, 1003}

// top24FromKinozal запрашивает оба календарных дня и проверяет время
// каждой публикации. Пустой вчерашний раздел не отменяет остальные запросы.
func (c *Comp) top24FromKinozal() ([]rutorItem, error) {
	type job struct{ cat, when int }
	jobs := []job{{1002, kzYesterday}}
	for _, when := range []int{kzToday, kzYesterday} {
		for _, cat := range top24KinozalCats {
			if cat == 1002 && when == kzYesterday {
				continue
			}
			jobs = append(jobs, job{cat, when})
		}
	}
	first, firstErr := c.fetchKinozalBrowse(jobs[0].cat, jobs[0].when, 0)
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		lists = [][]rutorItem{first}
	)
	for _, j := range jobs[1:] {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			items, err := c.fetchKinozalBrowse(j.cat, j.when, 0)
			if err != nil {
				return
			}
			mu.Lock()
			lists = append(lists, items)
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	now := time.Now()
	for i, list := range lists {
		var kept []rutorItem
		for _, it := range list {
			if inTopWindow(it.postedAt, now) {
				kept = append(kept, it)
			}
		}
		lists[i] = kept
	}
	out := mergeTop(lists...)
	if len(out) == 0 {
		if len(lists) == 1 && firstErr != nil {
			return nil, firstErr
		}
		return nil, errors.New("кинозал: свежих раздач нет")
	}
	return out, nil
}

// dropSameRelease убирает из items раздачи, которые уже есть в other с
// магнитом: то же название и год, размер в пределах 3 %. Сравнение по
// названию и размеру, потому что у раздач Кинозала нет хеша.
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

// releaseNameYear — русское название раздачи и год для сравнения раздач
// разных трекеров. Название обрезается на первом «/», «(», «[» или «|»: у
// rutor год стоит в скобках сразу за названием («Дюна (2024) WEB-DL»), у
// Кинозала — через косую черту («Дюна / Dune / 2024 / …»).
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

// top24FromRutor — блок «Топ за 24 часа» и свежие раздачи видеоразделов rutor.
func (c *Comp) top24FromRutor() ([]rutorItem, error) {
	// Сначала забираем /top/1: если основной домен заблокирован без VPN, один
	// проход находит живое зеркало (setRutorGood), и восемь запросов по
	// разделам не бьются разом в мёртвые домены. Если не ответил ни один —
	// выходим сразу, не нагружая сеть.
	block, topErr := c.fetchRutorTop()
	if topErr != nil && !strings.Contains(topErr.Error(), "пустая страница") {
		return nil, topErr
	}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		fresh [][]rutorItem
	)
	now := time.Now()
	var daily []rutorItem
	for _, it := range block {
		if freshDay(it, now) {
			daily = append(daily, it)
		}
	}
	for _, cat := range top24Cats {
		wg.Add(1)
		go func(cat int) {
			defer wg.Done()
			items, err := c.fetchRutorFrom("/browse/0/"+itoa(cat)+"/0/0", func(doc string) []rutorItem {
				return parseRutorRows(doc, 0)
			})
			if err != nil {
				return
			}
			var day []rutorItem
			for _, it := range items {
				if rutorInWindow(it, now, false) {
					day = append(day, it)
				}
			}
			mu.Lock()
			fresh = append(fresh, day)
			mu.Unlock()
		}(cat)
	}
	wg.Wait()
	if out := mergeTop(append([][]rutorItem{daily}, fresh...)...); len(out) > 0 {
		return out, nil
	}
	if topErr != nil {
		return nil, topErr
	}
	return nil, errors.New("rutor: свежих раздач нет")
}

// Лента быстрее десятков поисков и не привязана к одному набору фильмов.
// Если её нет, пробуем тренды, но с тем же ограничением на дату раздачи.
func (c *Comp) top24FromIndexers() ([]rutorItem, error) {
	if len(curCfg().TorznabSources) == 0 {
		return nil, errors.New("индексаторы не подключены (Настройки → Torznab, например JacRed)")
	}
	items, feedErr := c.top24FromFeeds(time.Now())
	if feedErr == nil || !tmdbConfigured() {
		return items, feedErr
	}
	items, err := c.top24FromTrends()
	if err != nil {
		return nil, errors.New(err.Error() + "; лента индексаторов: " + feedErr.Error())
	}
	return items, nil
}

// torznabCatsTop — категории Torznab для ленты: фильмы и сериалы (аниме и
// мультфильмы лежат внутри них).
var torznabCatsTop = []string{"2000", "5000"}

// torznabDate читает дату раздачи из ленты: RSS (RFC 1123) или ISO 8601.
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
	// Для дат без часового пояса принимаем московское время.
	// Явное смещение в RFC3339 или RSS всегда имеет приоритет.
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, topZone); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func freshIndexItem(it rutorItem, now time.Time) bool {
	t, ok := torznabDate(it.Date)
	return ok && inTopWindow(t, now)
}

// top24FromFeeds отбирает только публикации за последние 24 часа.
func (c *Comp) top24FromFeeds(now time.Time) ([]rutorItem, error) {
	srcs := curCfg().TorznabSources
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		lists [][]rutorItem
		errs  []string
	)
	for _, s := range srcs {
		for _, cat := range torznabCatsTop {
			wg.Add(1)
			go func(name, addr, key, cat string) {
				defer wg.Done()
				items, err := fetchTorznab(addr, key, "", cat, 0)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, name+": "+err.Error())
					return
				}
				var day []rutorItem
				for _, it := range items {
					if freshIndexItem(it, now) {
						day = append(day, it)
					}
				}
				lists = append(lists, day)
			}(s.Name, s.URL, s.APIKey, cat)
		}
	}
	wg.Wait()
	out := mergeTop(lists...)
	if len(out) == 0 {
		if len(errs) > 0 {
			return nil, errors.New(errs[0])
		}
		return nil, errors.New("в ленте нет свежих раздач (индексатор не отдаёт последние без запроса)")
	}
	return out, nil
}

// Сначала проверяем публикацию, затем сравниваем сиды. Тренд дня TMDB
// сам по себе не говорит ничего о возрасте раздачи.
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

// top24FromTrends — тренды TMDB за день, найденные через индексаторы. По
// каждому названию берётся раздача с наибольшим числом сидов.
func (c *Comp) top24FromTrends() ([]rutorItem, error) {
	var titles []string
	for _, kind := range []string{"movie", "tv"} {
		u, _ := discoverURL(kind, "", "any", "trending_day", 1)
		body, err := discoverFetch(u)
		if err != nil {
			continue
		}
		items, _, err := parseDiscover(body, kind, "any", "trending_day")
		if err != nil {
			continue
		}
		for _, it := range items {
			titles = append(titles, it.Title)
		}
	}
	if len(titles) == 0 {
		return nil, errors.New("TMDB не ответил")
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out []rutorItem
	)
	lanes := make(chan struct{}, 4)
	for _, t := range titles {
		wg.Add(1)
		go func(t string) {
			defer wg.Done()
			lanes <- struct{}{}
			defer func() { <-lanes }()
			res, err := c.torznabSearchAll(t, "", 0)
			if err != nil {
				return
			}
			best := bestDailyRelease(res.Items, t, time.Now())
			if best >= 0 {
				mu.Lock()
				out = append(out, res.Items[best])
				mu.Unlock()
			}
		}(t)
	}
	wg.Wait()
	if len(out) == 0 {
		return nil, errors.New("индексаторы ничего не нашли")
	}
	return mergeTop(out), nil
}
