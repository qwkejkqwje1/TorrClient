package main

// Подписки на сериалы: демон сам следит за выходом новых серий.
//
// Смысл в том, чтобы не спрашивать трекер руками каждый раз: подписался на
// сериал — и узнаёшь о новой серии событием в живую ленту. Позиция, от которой
// считается новизна, — последняя известная серия. Первая проверка новой
// подписки новизну не объявляет: иначе все найденные серии разом пришли бы как
// «новые», хотя вышли давно.

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// subsCheckEvery — как часто подписки проверяются сами. Полчаса: серии
	// выходят неделями, а чаще значит только лишние запросы к трекеру.
	subsCheckEvery = 30 * time.Minute
	// subsFirstCheck — пауза после запуска. Демон только что поднялся и сам
	// ещё занят: проверять подписки сразу — значит мешать первому показу.
	subsFirstCheck = 90 * time.Second
	// subsMinPause — раньше этого срока подписку не проверяют даже по кнопке.
	subsMinPause = 10 * time.Minute
	// subsSearchPause — пауза между запросами к трекеру: подписок может быть
	// десяток, и сыпать ими подряд невежливо.
	subsSearchPause = 2 * time.Second

	// subsMaxNew — сколько находок уходит в событие. Больше не нужно: событие
	// сообщает «есть новые», а не перевозит всю выдачу.
	subsMaxNew = 5
)

type subscription struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Query — что искать на трекере. Отличается от названия: подписка
	// называется так, как её видит человек, а ищется так, как это пишут в
	// раздачах. По умолчанию совпадает с названием.
	Query string `json:"query"`

	// Season/Episode — последняя известная серия. Ноль означает «ещё не
	// проверяли»: первая проверка запоминает, что уже вышло, и молчит.
	Season  int `json:"season"`
	Episode int `json:"episode"`

	// Dub — озвучка, которую ждёт человек («LostFilm»). Пусто — любая. С ней
	// новой считается только серия в этой озвучке: та же серия в другой
	// озвучке выходит раньше и не означает, что ждать больше нечего.
	Dub string `json:"dub,omitempty"`

	Provider string    `json:"provider"`
	Added    time.Time `json:"added"`
	Checked  time.Time `json:"checked"`
	LastSeen string    `json:"last_seen,omitempty"`
	NewCount int       `json:"new_count"`

	// Расписание по TMDB: последняя вышедшая в эфир серия и следующая.
	// Знает о выходе серии раньше, чем появится раздача.
	TmdbID      int       `json:"tmdb_id,omitempty"`
	AirSeason   int       `json:"air_season,omitempty"`
	AirEpisode  int       `json:"air_episode,omitempty"`
	AirDate     string    `json:"air_date,omitempty"`
	NextSeason  int       `json:"next_season,omitempty"`
	NextEpisode int       `json:"next_episode,omitempty"`
	NextAir     string    `json:"next_air,omitempty"`
	Ended       bool      `json:"ended,omitempty"`
	AirChecked  time.Time `json:"air_checked,omitempty"`
}

var (
	subsMu   sync.Mutex
	subsList []*subscription
)

// subsPath — подписки лежат в папке постоянных данных: потерять их нечем
// восстановить, а список набирается долго.
func subsPath() string {
	return filepath.Join(dataDir(), "subscriptions.json")
}

func loadSubs() {
	subsMu.Lock()
	defer subsMu.Unlock()
	// Подписки набираются месяцами, и потерять их — значит заводить заново.
	// Файл новой версии, битый и чужой формат оставляют список как есть, но не
	// стирают файл: перезапись уничтожила бы то, что не прочиталось.
	_ = readStateDoc(subsPath(), &subsList)
	// Подписки прежних версий хранили запросом всё название раздачи со
	// скобками — по нему трекер не находил ничего.
	for _, s := range subsList {
		s.Query = cleanSubQuery(s.Query)
	}
}

func saveSubs() error {
	subsMu.Lock()
	defer subsMu.Unlock()
	return writeStateDoc(subsPath(), subsList)
}

// ---------- разбор сезона и серии ----------

var (
	// «S01E02», «s1.e2», «s01_e02»
	// «S01E01-05», «S01E01-E05» — пачка серий: считается последняя.
	reSE = regexp.MustCompile(`(?i)s(\d{1,2})[\s._-]*e(\d{1,4})(?:\s*[-–—]\s*e?(\d{1,4}))?`)
	// «1x02» — запись, привычная по старым раздачам; «[01x01-10 из 10]» —
	// пачка серий, считается последняя. Прежде пачка не читалась вовсе (после
	// номера серии стоял дефис), и раздача первого сезона «1-10 из 10»
	// считалась десятой серией текущего — так подписка и сообщала о старых
	// сериях как о новых.
	reX = regexp.MustCompile(`(?i)(?:^|[\s._\[(])(\d{1,2})x(\d{1,3})(?:\s*[-–—]\s*(\d{1,3}))?(?:[\s._\])]|$)`)
	// «[S02]», «S02 1080p», «[S01-S03]», «S01-03» — сезон без серии. Диапазон —
	// собранный сериал, а не новый сезон.
	reSOnly = regexp.MustCompile(`(?i)(?:^|[\s._\[(])s(\d{1,2})(?:\s*[-–—]\s*s?(\d{1,2}))?(?:[\s._\])]|$)`)
	// «Сезоны 1-3», «сезон 3-4» — диапазон после слова.
	reSeasonAfterRange = regexp.MustCompile(`(?i)сезон\D{0,3}(\d{1,2})\s*[-–—]\s*(\d{1,2})\b`)
	// «1-8 сезон» — диапазон: сезоном считается его начало, иначе подписка
	// прыгнула бы на восьмой сезон, получив раздачу с первым.
	reSeasonRange = regexp.MustCompile(`(?i)(\d{1,2})\s*[-–—]\s*(\d{1,2})\s*сезон`)
	// «3 сезон», «6 сезон 1080p»
	reSeasonBefore = regexp.MustCompile(`(?i)(\d{1,2})\s*сезон`)
	// «Сезон 3», «сезон 3-4». Число обязано кончиться границей слова: иначе
	// «сезон 1080p» прочитался бы как сезон 10 — так и было, пока стояло \d{1,2}
	// без проверки. Отрицательный просмотр вперёд Go не поддерживает, а \b
	// после цифры делает то же самое.
	reSeasonAfter = regexp.MustCompile(`(?i)сезон\D{0,3}(\d{1,2})\b`)
	// «4 серия», «8 серии» — число перед словом. Основная запись на трекере.
	reEpisodeBefore = regexp.MustCompile(`(?i)(\d{1,4})\s*(?:сери[яийе]|эпизод|эп\.)`)
	// «серии 1-10», «серия 5», «эпизоды 1-12», «Episodes 1-5» — число после
	// слова; у диапазона берётся конец: вышла последняя серия пачки.
	reEpisodeWord = regexp.MustCompile(`(?i)(?:сери[яийе]|эпизод[ыа]?|эп\.|episodes?|ep\.?)\D{0,3}(\d{1,4})(?:\s*[-–—]\s*(\d{1,4}))?\b`)
	// «[1-12 из 24]», «[12 из 12]», «1-5 из 13» — запись аниме и мультсериалов.
	reEpisodeOf = regexp.MustCompile(`(?i)(?:(\d{1,4})\s*[-–—]\s*)?(\d{1,4})\s*(?:из|of)\s*(?:\d{1,4}|xx|\?+)`)
	// «[01-24]», «[TV] [1-12]» — диапазон серий в скобках без слов. Годы
	// («[2019-2020]») сюда не попадают: отсекаются отдельно.
	reEpisodeBracket = regexp.MustCompile(`\[(\d{1,4})\s*[-–—]\s*(\d{1,4})\]`)
	// «[TV-2]», «ТВ-3», «Season 2» — сезон в записи аниме и зарубежных раздач.
	reSeasonTV = regexp.MustCompile(`(?i)(?:\b(?:tv|тв)[-\s]?|season\s*)(\d{1,2})\b`)
)

// parseEpisode достаёт из названия раздачи сезон и серию.
//
// Возвращает ok=false, когда ни сезона, ни серии в названии нет: сравнивать
// тогда нечего, и раздача в расчёт не берётся. Серия может быть нулевой —
// «сезон целиком»: сезон известен, а номер серии нет.
func parseEpisode(title string) (season, episode int, ok bool) {
	in, ok := parseEpisodeInfo(title)
	return in.Season, in.Episode, ok
}

// seasonAfterRange — «Сезоны 1-3», но не «Сезон: 1-8 серии»: диапазон, за
// которым идёт слово «серии», — это серии, а не сезоны.
func seasonAfterRange(title string) []string {
	loc := reSeasonAfterRange.FindStringSubmatchIndex(title)
	if loc == nil {
		return nil
	}
	rest := strings.ToLower(strings.TrimLeft(title[loc[1]:], " ._"))
	if strings.HasPrefix(rest, "сери") || strings.HasPrefix(rest, "эпизод") || strings.HasPrefix(rest, "из") {
		return nil
	}
	return []string{title[loc[0]:loc[1]], title[loc[2]:loc[3]], title[loc[4]:loc[5]]}
}

// epInfo — что сказано о серии в названии раздачи.
type epInfo struct {
	Season, Episode int
	// SeasonSet — сезон назван явно. Без него сезон приписывает подписка.
	SeasonSet bool
	// Multi — в раздаче несколько сезонов («1-8 сезон», «S01-S03»): это
	// собранный сериал, новой серией он не бывает.
	Multi bool
}

// parseEpisodeInfo — разбор названия с признаками явного сезона и собрания
// сезонов. Сезоном диапазона считается его начало: иначе подписка прыгнула
// бы на восьмой сезон, получив раздачу с первым.
func parseEpisodeInfo(title string) (epInfo, bool) {
	var in epInfo
	if m := reSE.FindStringSubmatch(title); m != nil {
		in.Season, in.Episode, in.SeasonSet = atoiSafe(m[1]), atoiSafe(m[2]), true
		if m[3] != "" && atoiSafe(m[3]) > in.Episode {
			in.Episode = atoiSafe(m[3])
		}
		return in, true
	}
	if m := reX.FindStringSubmatch(title); m != nil {
		in.Season, in.Episode, in.SeasonSet = atoiSafe(m[1]), atoiSafe(m[2]), true
		if m[3] != "" && atoiSafe(m[3]) > in.Episode {
			in.Episode = atoiSafe(m[3])
		}
		return in, true
	}
	// Порядок важен: у Кинозала «(2 сезон: 1-8 серии из 8)» — после слова
	// «сезон» стоит диапазон серий, а не сезонов, поэтому «N сезон» читается
	// раньше записи «Сезоны 1-3».
	if m := reSeasonRange.FindStringSubmatch(title); m != nil {
		in.Season, in.SeasonSet = atoiSafe(m[1]), true
		in.Multi = atoiSafe(m[2]) > in.Season
	} else if m := reSeasonBefore.FindStringSubmatch(title); m != nil {
		in.Season, in.SeasonSet = atoiSafe(m[1]), true
	} else if m := seasonAfterRange(title); m != nil {
		in.Season, in.SeasonSet = atoiSafe(m[1]), true
		in.Multi = atoiSafe(m[2]) > in.Season
	} else if m := reSeasonAfter.FindStringSubmatch(title); m != nil {
		in.Season, in.SeasonSet = atoiSafe(m[1]), true
	} else if m := reSeasonTV.FindStringSubmatch(title); m != nil {
		in.Season, in.SeasonSet = atoiSafe(m[1]), true
	} else if m := reSOnly.FindStringSubmatch(title); m != nil {
		in.Season, in.SeasonSet = atoiSafe(m[1]), true
		in.Multi = m[2] != "" && atoiSafe(m[2]) > in.Season
	}
	episodeOK := false
	if m := reEpisodeOf.FindStringSubmatch(title); m != nil {
		in.Episode, episodeOK = atoiSafe(m[2]), true
	} else if m := reEpisodeBefore.FindStringSubmatch(title); m != nil {
		in.Episode, episodeOK = atoiSafe(m[1]), true
	} else if m := reEpisodeWord.FindStringSubmatch(title); m != nil {
		in.Episode, episodeOK = atoiSafe(m[1]), true
		if m[2] != "" && atoiSafe(m[2]) > in.Episode {
			in.Episode = atoiSafe(m[2])
		}
	} else if m := reEpisodeBracket.FindStringSubmatch(title); m != nil {
		a, b := atoiSafe(m[1]), atoiSafe(m[2])
		if !(a >= 1900 && b >= 1900) && b >= a {
			in.Episode, episodeOK = b, true
		}
	}
	if in.SeasonSet || episodeOK {
		return in, true
	}
	return epInfo{}, false
}

// subEpisode — сезон и серия для сравнения с известной позицией подписки.
//
// Отличается от parseEpisode одним: раздача без сезона в названии («5 серия»)
// относится к известному сезону подписки. Сезон пишут не в каждой раздаче, а
// серии выходят подряд — без этого правила такая находка не двигала бы подписку
// никогда. Пока сезон неизвестен, такая раздача считается первым сезоном.
func subEpisode(title string, wasSeason int) (season, episode int, ok bool) {
	season, episode, ok = parseEpisode(title)
	if !ok {
		return 0, 0, false
	}
	if season == 0 && episode > 0 {
		// Аниме и мультсериалы сезон часто не пишут вовсе: «[1-12 из 24]».
		// Такая раздача — первый сезон, пока подписка не знает другого.
		season = wasSeason
		if season == 0 {
			season = 1
		}
	}
	return season, episode, true
}

// newerEpisode отвечает, вышла ли серия позже известной.
func newerEpisode(season, episode, wasSeason, wasEpisode int) bool {
	if season != wasSeason {
		return season > wasSeason
	}
	return episode > wasEpisode
}

// normTitle приводит название к виду, по которому сравнивают: без регистра, без
// знаков и с «ё», приведённой к «е». Иначе «Ведьмак» не совпадёт с «Ведьмакъ»
// или с названием, где между словами стоит точка вместо пробела.
func normTitle(s string) string {
	// Сначала регистр, потом «ё»: прежде замена шла до ToLower, и заглавная
	// «Ё» оставалась «ё» — «ЁЛКИ» и «Елки» считались разными названиями.
	low := strings.ReplaceAll(strings.ToLower(s), "ё", "е")
	var b strings.Builder
	prevSpace := false
	for _, r := range low {
		keep := (r >= 'а' && r <= 'я') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !keep {
			// Знак — то же, что пробел: «Доктор.Хаус» и «Доктор Хаус» — один
			// сериал, а два пробела подряд не должны удлинять строку.
			if !prevSpace {
				b.WriteRune(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

// matchSub отвечает, годится ли находка под подписку.
//
// Совпадение проверяется по границам слов, а не простым поиском подстроки:
// «Ведьмак 2» — другой сериал, и находить его в «Ведьмак (2019)» он не должен
// только потому, что год начинается с той же цифры. Через Contains так и
// получалось — подписка на «Дом 2» считала новой любую раздачу с годом 2019.
func matchSub(itemTitle, sub string) bool {
	item, want := normTitle(itemTitle), normTitle(sub)
	if want == "" {
		return false
	}
	for from := 0; from < len(item); {
		i := strings.Index(item[from:], want)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(want)
		if (start == 0 || item[start-1] == ' ') && (end == len(item) || item[end] == ' ') {
			return true
		}
		from = start + 1
	}
	return false
}

// ---------- проверка ----------

// subSearch — поиск по трекеру. Тип, а не прямой вызов: проверка подписок
// должна быть проверяемой без сети, а подменить метод структуры нельзя.
type subSearch func(query string) ([]rutorItem, error)

// rutorSearchAll ищет по всем категориям: сериал может оказаться и в
// зарубежных, и в наших, и в аниме, а подписка не знает, кем он вышел.
func (c *Comp) rutorSearchAll(q string) ([]rutorItem, error) {
	return c.rutorSearch(q, 0, 0)
}

// checkSubsWith проверяет все подписки и сообщает о новых сериях. Возвращает
// число подписок, по которым новизна найдена.
func (c *Comp) checkSubsWith(search subSearch, force bool) int {
	subsMu.Lock()
	list := make([]*subscription, len(subsList))
	copy(list, subsList)
	subsMu.Unlock()

	found := 0
	for _, sub := range list {
		if !force && time.Since(sub.Checked) < subsMinPause {
			continue
		}
		if c.checkOneSub(search, sub) {
			found++
		}
		time.Sleep(subsSearchPause)
	}
	// Запоминается и то, что новизны не было: позиция «последняя известная
	// серия» сдвинулась, и без записи следующая проверка объявила бы ту же
	// серию новой.
	saveSubs()
	return found
}

// checkOneSub проверяет одну подписку: раздачи и, при ключе TMDB, эфир.
func (c *Comp) checkOneSub(search subSearch, sub *subscription) bool {
	items, err := search(sub.Query)
	found := err == nil && len(items) > 0 && c.noteSubResult(sub, items)
	subsMu.Lock()
	// Проверка без находок — тоже проверка: иначе карточка вечно писала бы
	// «ещё не проверялась», хотя трекер спрашивали.
	sub.Checked = time.Now()
	subsMu.Unlock()
	if c.subSearch == nil && subsAirDue(sub) {
		c.noteSubAir(sub)
		markSubAirChecked(sub)
	}
	return found
}

// noteSubResult разбирает выдачу по одной подписке.
//
// Возвращает признак «объявлена новизна». Первая проверка подписки новизну не
// объявляет: она только запоминает, что уже вышло, — иначе все давние серии
// пришли бы как новые.
//
// Позиция подписки только растёт. Прежде она ставилась на лучшую серию
// текущей выдачи — и откатывалась назад, когда очередной ответ трекера был
// беднее прошлого (rutor не ответил, ответили индексаторы, раздачу убрали). Уже
// объявленная серия при следующей проверке снова оказывалась «новой», и
// подписка на «Дом Дракона» присылала одно и то же уведомление раз за разом.
func (c *Comp) noteSubResult(sub *subscription, items []rutorItem) bool {
	subsMu.Lock()
	wasS, wasE, query, dub := sub.Season, sub.Episode, sub.Query, sub.Dub
	air := subAirBoundOf(sub)
	subsMu.Unlock()

	finds := subFinds(items, query, wasS, dub, air)
	if len(finds) == 0 {
		return false
	}
	best := finds[0]

	subsMu.Lock()
	defer subsMu.Unlock()
	sub.Checked = time.Now()
	// Первая проверка новизну не объявляет: она только запоминает, что уже
	// вышло. Иначе все давние серии пришли бы разом как новые. Так же молча
	// чинится позиция, которой не может быть по расписанию TMDB (её сдвинула
	// ошибка разбора прежних версий): от неё новизну не считают.
	if (wasS == 0 && wasE == 0) || !air.plausible(wasS, wasE) {
		sub.Season, sub.Episode = best.season, best.episode
		return false
	}
	var fresh []rutorItem
	for _, f := range finds {
		if newerEpisode(f.season, f.episode, wasS, wasE) {
			fresh = append(fresh, f.item)
		}
	}
	if len(fresh) == 0 {
		return false
	}
	n := episodesBetween(wasS, wasE, best.season, best.episode)
	sub.Season, sub.Episode = best.season, best.episode
	sub.NewCount += n
	sub.LastSeen = best.item.Title
	// Событие уходит после сдвига позиции: в нём названа серия, до которой
	// подписка досмотрела, а не та, что была известна прежде.
	announceSubs(sub, fresh, n)
	return true
}

// subFind — раздача, опознанная как серия подписки.
type subFind struct {
	item            rutorItem
	season, episode int
}

// subFinds отбирает из выдачи серии подписки и ставит их от новой к старой
// (внутри серии — по сидам). Не берутся:
//   - чужие названия и раздачи без сезона и серии;
//   - собранные сезоны («1-8 сезон», «S01-S03») — это не новая серия;
//   - раздача без номера сезона, вышедшая годом раньше раздач известного
//     сезона: это прошлый сезон, а не продолжение текущего;
//   - серия, которой по расписанию TMDB ещё нет в эфире, — ошибка разбора;
//   - при выбранной озвучке — раздачи без неё.
func subFinds(items []rutorItem, query string, wasSeason int, dub string, air subAirBound) []subFind {
	type parsed struct {
		it   rutorItem
		info epInfo
		year int
	}
	var all []parsed
	curYear := 0
	for _, it := range items {
		if !matchSub(it.Title, query) {
			continue
		}
		info, ok := parseEpisodeInfo(it.Title)
		if !ok || info.Multi {
			continue
		}
		if dub != "" && !releaseHasDub(it.Title, dub) {
			continue
		}
		_, y := kinozalTitleParts(it.Title)
		p := parsed{it, info, atoiSafe(y)}
		if wasSeason > 0 && info.SeasonSet && info.Season == wasSeason && p.year > curYear {
			curYear = p.year
		}
		all = append(all, p)
	}
	var out []subFind
	for _, p := range all {
		s, e := p.info.Season, p.info.Episode
		if !p.info.SeasonSet {
			if e == 0 {
				continue
			}
			if curYear > 0 && p.year > 0 && p.year < curYear {
				continue
			}
			s = wasSeason
			if s == 0 {
				s = 1
			}
		}
		if !air.plausible(s, e) {
			continue
		}
		out = append(out, subFind{p.it, s, e})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.season != b.season || a.episode != b.episode {
			return newerEpisode(a.season, a.episode, b.season, b.episode)
		}
		return a.item.Seed > b.item.Seed
	})
	return out
}

// episodesBetween — сколько серий вышло между позициями: в пределах сезона —
// разница номеров, с переходом сезона — номер серии нового сезона.
func episodesBetween(s0, e0, s1, e1 int) int {
	n := e1
	if s1 == s0 {
		n = e1 - e0
	}
	if n < 1 {
		n = 1
	}
	return n
}

// subAirBound — что известно о выходе серий по TMDB: дальше этого раздача
// быть не может.
type subAirBound struct {
	ok                      bool
	season, episode         int
	nextSeason, nextEpisode int
	ended                   bool
}

// subAirBoundOf берёт расписание подписки, если сверка была недавно.
// Вызывается под subsMu.
func subAirBoundOf(sub *subscription) subAirBound {
	if sub.AirSeason == 0 || time.Since(sub.AirChecked) > 48*time.Hour {
		return subAirBound{}
	}
	return subAirBound{true, sub.AirSeason, sub.AirEpisode, sub.NextSeason, sub.NextEpisode, sub.Ended}
}

// plausible отвечает, могла ли серия уже выйти. Запас в одну серию — на
// разницу часовых поясов и на раздачи, вышедшие раньше обновления TMDB.
// Следующий сезон допустим, пока сериал не закончен: TMDB узнаёт о нём не
// сразу.
func (b subAirBound) plausible(season, episode int) bool {
	if !b.ok {
		return true
	}
	if season != b.season {
		return season < b.season || !b.ended
	}
	limit := b.episode + 1
	if b.nextSeason == season && b.nextEpisode > limit {
		limit = b.nextEpisode
	}
	return episode <= limit
}

// bestEpisode находит самую позднюю серию в выдаче.
func bestEpisode(items []rutorItem, sub string, wasSeason int) (season, episode int, ok bool) {
	finds := subFinds(items, sub, wasSeason, "", subAirBound{})
	if len(finds) == 0 {
		return 0, 0, false
	}
	return finds[0].season, finds[0].episode, true
}

// announceSubs сообщает интерфейсу о новых сериях. count — сколько серий
// прибавилось (интерфейс прибавляет его к счётчику), а не сколько нашлось
// раздач: одна серия в пяти качествах — это одна новая серия.
func announceSubs(sub *subscription, fresh []rutorItem, count int) {
	if len(fresh) > subsMaxNew {
		fresh = fresh[:subsMaxNew]
	}
	events.broadcast("subs", map[string]any{
		"id":      sub.ID,
		"title":   sub.Title,
		"season":  sub.Season,
		"episode": sub.Episode,
		"count":   count,
		"items":   fresh,
	})
}

// subsWatcher проверяет подписки по расписанию.
func (c *Comp) subsWatcher() {
	time.Sleep(subsFirstCheck)
	t := time.NewTicker(subsCheckEvery)
	defer t.Stop()
	for range t.C {
		c.checkSubs(false)
	}
}

// checkSubs проверяет подписки по расписанию и по кнопке.
//
// Поиск берётся из c.subSearch, а не вызывается напрямую: без подмены кнопка
// «проверить» поднимала бы настоящий запрос к трекеру прямо в тестах — сеть
// в проверке не должна участвовать, а запрос ушёл бы мимо подставы.
func (c *Comp) checkSubs(force bool) {
	search := c.subSearch
	if search == nil {
		search = c.subsSearchAll
	}
	c.checkSubsWith(search, force)
}

// ---------- API ----------

func (c *Comp) apiSubs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		subsMu.Lock()
		out := make([]*subscription, len(subsList))
		for i, s := range subsList {
			cp := *s
			out[i] = &cp
		}
		subsMu.Unlock()
		jj(w, map[string]any{"subs": out})
	case http.MethodPost:
		var in struct {
			Action string `json:"action"`
			ID     string `json:"id"`
			Title  string `json:"title"`
			Query  string `json:"query"`
			Dub    string `json:"dub"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "неразборчивый запрос")
			return
		}
		switch in.Action {
		case "add":
			sub, err := addSub(in.Title, in.Query)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			// Озвучка задаётся вместе с подпиской — до первой проверки: иначе
			// точкой отсчёта стала бы самая быстрая студия, и первая серия в
			// выбранной озвучке не считалась бы новой.
			if strings.TrimSpace(in.Dub) != "" {
				setSubDub(sub.ID, in.Dub)
			}
			// Ответ пишется со снимка: проверка ниже меняет подписку в своей
			// горутине, а кодировщик JSON читал бы её без замка.
			subsMu.Lock()
			snap := *sub
			subsMu.Unlock()
			// Новая подписка проверяется сразу: полчаса «ещё не проверялась»
			// выглядели так, будто подписка не работает.
			if snap.Checked.IsZero() && c.subSearch == nil {
				go func() {
					c.checkOneSub(c.subsSearchAll, sub)
					saveSubs()
					events.broadcast("subs_changed", map[string]any{"id": sub.ID})
				}()
			}
			jj(w, map[string]any{"ok": true, "sub": &snap})
		case "remove":
			removeSub(in.ID)
			jj(w, map[string]any{"ok": true})
		case "seen":
			// Сброс счётчика новизны: посмотрел — значит, больше не новое.
			markSubSeen(in.ID)
			jj(w, map[string]any{"ok": true})
		case "dub":
			// Озвучка, которую ждут: новой станет серия только в ней. Пусто —
			// любая озвучка.
			if !setSubDub(in.ID, in.Dub) {
				writeJSONError(w, http.StatusNotFound, "подписка не найдена")
				return
			}
			jj(w, map[string]any{"ok": true})
		case "check":
			// Проверка по кнопке: сразу, а не по расписанию.
			go c.checkSubs(true)
			jj(w, map[string]any{"ok": true})
		default:
			writeJSONError(w, http.StatusBadRequest, "неизвестное действие: "+in.Action)
		}
	default:
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
	}
}

// addSub заводит подписку. Повторно ту же не заводим: две подписки на один
// сериал означали бы два запроса к трекеру и два сообщения об одном и том же.
func addSub(title, query string) (*subscription, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errSubNoTitle
	}
	q := strings.TrimSpace(query)
	if q == "" {
		q = title
	}
	q = cleanSubQuery(q)
	subsMu.Lock()
	defer subsMu.Unlock()
	for _, s := range subsList {
		if normTitle(s.Title) == normTitle(title) {
			return s, nil
		}
	}
	sub := &subscription{
		ID:       "s" + time.Now().Format("20060102150405") + "-" + strconv.Itoa(len(subsList)),
		Title:    title,
		Query:    q,
		Provider: "rutor",
		Added:    time.Now(),
	}
	subsList = append(subsList, sub)
	// Новая подписка пишется сразу: без этой записи она жила бы до перезапуска
	// демона, а после него интерфейс показывал бы пустой список — и человек
	// заводил бы подписку заново.
	saveSubsLocked()
	return sub, nil
}

// removeSub убирает подписку.
func removeSub(id string) {
	subsMu.Lock()
	defer subsMu.Unlock()
	kept := subsList[:0]
	for _, s := range subsList {
		if s.ID != id {
			kept = append(kept, s)
		}
	}
	subsList = kept
	saveSubsLocked()
}

// markSubSeen обнуляет счётчик новых серий.
func markSubSeen(id string) {
	subsMu.Lock()
	defer subsMu.Unlock()
	for _, s := range subsList {
		if s.ID == id {
			s.NewCount = 0
		}
	}
	saveSubsLocked()
}

// setSubDub запоминает озвучку подписки. Позиция не сбрасывается: серии,
// которые уже вышли, новыми от смены озвучки не становятся.
func setSubDub(id, dub string) bool {
	dub = canonDub(dub)
	if len([]rune(dub)) > 60 {
		dub = string([]rune(dub)[:60])
	}
	subsMu.Lock()
	defer subsMu.Unlock()
	for _, s := range subsList {
		if s.ID == id {
			s.Dub = dub
			saveSubsLocked()
			return true
		}
	}
	return false
}

// saveSubsLocked пишет список. Вызывается под subsMu.
func saveSubsLocked() {
	_ = writeStateDoc(subsPath(), subsList)
}

// errSubNoTitle — отказ «не названо, за чем следить»: пустая подписка молча
// создала бы запись, по которой трекер спрашивать нечем.
var errSubNoTitle = errors.New("не названо, за чем следить")
