package main

// Озвучка сериалов.
//
// Один и тот же сезон выходит в десятке озвучек, и человек обычно смотрит
// одну: LostFilm, HDrezka, «Кубик в Кубе». Здесь три вещи:
//   - какие озвучки названы в раздаче (dubsOf) — по названию раздачи;
//   - какую озвучку выбрал человек для сериала (/api/dubs, dubs.json);
//   - какую звуковую дорожку включить плееру, когда в файле их несколько
//     (ffprobe TorrServer → --audio-track у VLC, --aid у mpv).

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// dubStudio — студия озвучки и то, как её пишут в раздачах.
type dubStudio struct {
	Name string
	re   *regexp.Regexp
}

// wordRe — образец, ограниченный словом с обеих сторон. \b в Go понимает
// только латиницу, поэтому граница — любой знак, не буква и не цифра.
func wordRe(alts string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:` + alts + `)(?:$|[^\p{L}\p{N}])`)
}

// dubStudios — известные студии. Порядок важен только для показа: первой
// стоит та, что встречается чаще.
var dubStudios = []dubStudio{
	{"LostFilm", wordRe(`lost\s*film|лостфильм`)},
	{"HDrezka Studio", wordRe(`hd\s*rezka(?:\s*studio)?|rezka|резка`)},
	{"TVShows", wordRe(`tv\s*shows`)},
	{"NewStudio", wordRe(`new\s*studio`)},
	{"AlexFilm", wordRe(`alex\s*film`)},
	{"Jaskier", wordRe(`jaskier|яскьер`)},
	{"BaibaKo", wordRe(`baibako`)},
	{"Кубик в Кубе", wordRe(`кубик\s*в\s*кубе|kubik\s*v\s*kube|kubik3`)},
	{"Кураж-Бамбей", wordRe(`кураж[\s-]*бамбей|kurazh[\s-]*bambey`)},
	{"NovaMedia", wordRe(`nova\s*media`)},
	{"Amedia", wordRe(`amedia`)},
	{"Red Head Sound", wordRe(`red\s*head\s*sound`)},
	{"Пифагор", wordRe(`пифагор|pifagor`)},
	{"SDI Media", wordRe(`sdi\s*media`)},
	{"Ozz", wordRe(`ozz(?:\s*tv)?`)},
	{"ColdFilm", wordRe(`cold\s*film`)},
	{"IdeaFilm", wordRe(`idea\s*film`)},
	{"GoLTFilm", wordRe(`golt\s*film`)},
	{"Videofilm", wordRe(`videofilm|видеофильм`)},
	{"Flarrow Films", wordRe(`flarrow\s*films?`)},
	{"TVShows", wordRe(`тв\s*шоус`)},
	{"Wink", wordRe(`wink`)},
	{"Okko", wordRe(`okko`)},
	{"Кинопоиск", wordRe(`кинопоиск|kinopoisk`)},
	{"Иви", wordRe(`ivi|иви`)},
	{"AniLibria", wordRe(`ani\s*libria|анилибрия`)},
	{"AniDUB", wordRe(`ani\s*dub`)},
	{"AniMedia", wordRe(`ani\s*media`)},
	{"SHIZA Project", wordRe(`shiza(?:\s*project)?`)},
	{"Dream Cast", wordRe(`dream\s*cast`)},
	{"Studio Band", wordRe(`studio\s*band`)},
	{"Гоблин", wordRe(`гоблин|goblin|пучков`)},
	{"Дубляж", wordRe(`дубляж|дублированный|dub|д|дб`)},
}

// dubsOf — озвучки, названные в раздаче или в имени дорожки, без повторов.
// Пусто — озвучка не названа (или неизвестна).
func dubsOf(title string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range dubStudios {
		if seen[d.Name] || !d.re.MatchString(title) {
			continue
		}
		seen[d.Name] = true
		out = append(out, d.Name)
	}
	return out
}

// canonDub приводит название озвучки к виду из списка студий: «lostfilm»,
// «LostFilm» и «Лостфильм» — одно и то же. Неизвестная студия остаётся как
// есть.
func canonDub(dub string) string {
	dub = strings.TrimSpace(dub)
	if dub == "" {
		return ""
	}
	if ds := dubsOf(dub); len(ds) > 0 {
		return ds[0]
	}
	return dub
}

// releaseHasDub — есть ли в раздаче выбранная озвучка.
func releaseHasDub(title, dub string) bool {
	want := canonDub(dub)
	if want == "" {
		return true
	}
	for _, d := range dubsOf(title) {
		if d == want {
			return true
		}
	}
	// Студии нет в списке: ищем её название как слово.
	return matchSub(title, want)
}

// ---------- выбор человека: озвучка для сериала ----------

var (
	dubsMu    sync.Mutex
	dubsPrefs = map[string]string{}
)

func dubsPath() string { return filepath.Join(dataDir(), "dubs.json") }

func loadDubs() {
	m := map[string]string{}
	_ = readStateDoc(dubsPath(), &m)
	dubsMu.Lock()
	dubsPrefs = m
	dubsMu.Unlock()
}

// dubPref — выбранная озвучка сериала (ключ — название без знаков и регистра).
func dubPref(series string) string {
	k := normTitle(series)
	if k == "" {
		return ""
	}
	dubsMu.Lock()
	defer dubsMu.Unlock()
	return dubsPrefs[k]
}

func setDubPref(series, dub string) error {
	k := normTitle(series)
	if k == "" {
		return errors.New("не названо, для какого сериала озвучка")
	}
	dub = canonDub(dub)
	if len([]rune(dub)) > 60 {
		dub = string([]rune(dub)[:60])
	}
	dubsMu.Lock()
	defer dubsMu.Unlock()
	if dub == "" {
		delete(dubsPrefs, k)
	} else {
		dubsPrefs[k] = dub
	}
	return writeStateDoc(dubsPath(), dubsPrefs)
}

// apiDubs: GET — все выборы и список известных студий; POST {series, dub} —
// запомнить (пустая озвучка — забыть).
func (c *Comp) apiDubs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		dubsMu.Lock()
		out := make(map[string]string, len(dubsPrefs))
		for k, v := range dubsPrefs {
			out[k] = v
		}
		dubsMu.Unlock()
		names := []string{}
		seen := map[string]bool{}
		for _, d := range dubStudios {
			if !seen[d.Name] {
				seen[d.Name] = true
				names = append(names, d.Name)
			}
		}
		jj(w, map[string]any{"ok": true, "prefs": out, "studios": names})
	case http.MethodPost:
		var in struct {
			Series string `json:"series"`
			Dub    string `json:"dub"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "неразборчивый запрос")
			return
		}
		if err := setDubPref(in.Series, in.Dub); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		jj(w, map[string]any{"ok": true, "series": normTitle(in.Series), "dub": canonDub(in.Dub)})
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "только GET и POST")
	}
}

// ---------- звуковая дорожка в файле ----------

// ffpStream — дорожка из ответа ffprobe TorrServer (/ffp/{hash}/{id}).
type ffpStream struct {
	Index     int               `json:"index"`
	CodecType string            `json:"codec_type"`
	Tags      map[string]string `json:"tags"`
}

var (
	ffpClient  = &http.Client{Timeout: 7 * time.Second}
	ffpCacheMu sync.Mutex
	ffpCache   = map[string][]ffpStream{}
)

// probeStreams спрашивает у TorrServer дорожки файла. Ответ кэшируется: в
// файле ничего не меняется, а ffprobe по сети занимает секунды.
func probeStreams(hash string, id int) ([]ffpStream, error) {
	key := strings.ToLower(hash) + ":" + fmt.Sprint(id)
	ffpCacheMu.Lock()
	if s, ok := ffpCache[key]; ok {
		ffpCacheMu.Unlock()
		return s, nil
	}
	ffpCacheMu.Unlock()
	prof := curCfg().active()
	if prof == nil {
		return nil, errors.New("нет активного сервера")
	}
	target := strings.TrimRight(prof.URL, "/") + "/ffp/" + url.PathEscape(hash) + "/" + fmt.Sprint(id)
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	if prof.User != "" {
		req.SetBasicAuth(prof.User, prof.Pass)
	}
	resp, err := ffpClient.Do(req)
	if err != nil {
		return nil, errors.New("сервер не ответил на ffprobe")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ffprobe сервера: код %d", resp.StatusCode)
	}
	var out struct {
		Streams []ffpStream `json:"streams"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, errors.New("ffprobe сервера ответил неразборчиво")
	}
	ffpCacheMu.Lock()
	if len(ffpCache) > 200 {
		ffpCache = map[string][]ffpStream{}
	}
	ffpCache[key] = out.Streams
	ffpCacheMu.Unlock()
	return out.Streams, nil
}

// audioTrackFor — номер звуковой дорожки (с нуля, среди звуковых) с нужной
// озвучкой и её подпись. Имя дорожки ищется в title и handler_name: так её
// подписывают и в MKV, и в MP4.
func audioTrackFor(streams []ffpStream, dub string) (track int, label string, ok bool) {
	want := canonDub(dub)
	if want == "" {
		return 0, "", false
	}
	n := 0
	for _, s := range streams {
		if !strings.EqualFold(s.CodecType, "audio") {
			continue
		}
		var title, handler string
		for k, v := range s.Tags {
			switch strings.ToLower(k) {
			case "title":
				title = v
			case "handler_name":
				handler = v
			}
		}
		name := strings.TrimSpace(title + " " + handler)
		if name != "" && releaseHasDub(name, want) {
			return n, name, true
		}
		n++
	}
	return 0, "", false
}

// audioTrackArgs — ключ плеера, включающий дорожку track (с нуля). Не все
// плееры умеют выбрать дорожку из командной строки: MPC и PotPlayer берут её
// из своих настроек языка.
func audioTrackArgs(player string, track int) []string {
	switch player {
	case "vlc":
		return []string{fmt.Sprintf("--audio-track=%d", track)}
	case "mpv":
		return []string{fmt.Sprintf("--aid=%d", track+1)}
	}
	return nil
}

// dubLaunch — что сделано с озвучкой при запуске: интерфейс говорит об этом
// человеку, а не молчит.
type dubLaunch struct {
	Wanted  string `json:"wanted"`
	Track   int    `json:"track"`
	Label   string `json:"label,omitempty"`
	Applied bool   `json:"applied"`
	Why     string `json:"why,omitempty"`
}

// planDubLaunch подбирает дорожку для запуска. Ошибка ffprobe запуск не
// останавливает: плеер откроется со своей дорожкой по умолчанию.
func planDubLaunch(player, hash string, id int, dub string, probe func(string, int) ([]ffpStream, error)) (dubLaunch, []string) {
	d := dubLaunch{Wanted: canonDub(dub)}
	if d.Wanted == "" || hash == "" || id <= 0 {
		return d, nil
	}
	if audioTrackArgs(player, 0) == nil {
		d.Why = "этот плеер не выбирает дорожку из командной строки — выберите её в меню «Аудио»"
		return d, nil
	}
	streams, err := probe(hash, id)
	if err != nil {
		d.Why = "дорожки не прочитаны: " + err.Error()
		return d, nil
	}
	track, label, ok := audioTrackFor(streams, d.Wanted)
	if !ok {
		d.Why = "в файле нет дорожки с этой озвучкой"
		return d, nil
	}
	d.Track, d.Label, d.Applied = track, label, true
	return d, audioTrackArgs(player, track)
}
