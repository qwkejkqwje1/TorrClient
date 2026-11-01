package main

// Временные файлы программ, которые запускает TorrClient.
//
// TorrServer и плееры получают окружение демона, а с ним — системный %TEMP%:
// на Windows это профиль пользователя на диске C:. Обычная сборка TorrServer
// туда не пишет (проверено по исходникам MatriX.148 вместе с библиотеками), но
// сборка с GStreamer кладёт туда реестр модулей, а плееры и будущие версии
// сервера — как придётся. Убирать за ними некому: сама Windows %TEMP% не чистит,
// и файлы копятся там, где их не видно.
//
// Поэтому TEMP и TMP дочерних программ ведут в подпапку tc-temp папки кэша —
// туда, где пользователь сам велел держать одноразовые данные, — а то, что там
// залежалось, удаляется при запуске демона. Окно, которое поднимает TorrServer
// само, выбирает ту же папку тем же правилом (app/childtemp.go).

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	// childTempName — подпапка в папке кэша. Не «temp»: папку кэша можно
	// указать на корень диска, где своя temp уже бывает, а чистить чужой
	// каталог нельзя.
	childTempName = "tc-temp"
	// childTempMarker отличает свою папку от совпавшей по имени чужой: метка
	// кладётся только при создании, и чистится только папка с меткой.
	childTempMarker = ".torrclient-temp"
	// childTempMaxAge — сколько не менявшаяся запись ещё считается нужной.
	// Сутки с запасом перекрывают любой просмотр: плеер, начатый до перезапуска
	// демона, своих файлов не лишится.
	childTempMaxAge = 24 * time.Hour
)

// childTempPath — где лежит папка временных файлов, без её создания: для
// журнала и для чистки, которой несозданная папка не нужна.
func childTempPath() string { return filepath.Join(cacheDir(), childTempName) }

// childTempDir — созданная папка временных файлов дочерних программ. Пустая
// строка — создать не вышло (диск кэша отключён): тогда программа получает
// системную папку, а не отказ на запуске.
func childTempDir() string {
	dir := childTempPath()
	if !ensureChildTempDir(dir) {
		return ""
	}
	return dir
}

// ensureChildTempDir создаёт папку с меткой. Метка пишется только при
// создании: каталог, который уже был, остаётся без неё и не чистится никогда.
func ensureChildTempDir(dir string) bool {
	st, err := os.Stat(dir)
	if err == nil {
		return st.IsDir()
	}
	if !os.IsNotExist(err) {
		return false
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	// Метка не записалась — папка всё равно годится, просто чиститься не будет.
	_ = os.WriteFile(filepath.Join(dir, childTempMarker),
		[]byte("TorrClient: временные файлы TorrServer и плееров. Папку можно удалить целиком.\n"), 0o644)
	return true
}

// withTempEnv возвращает env, в котором TEMP, TMP и TMPDIR указывают на dir.
// Прежние значения убираются, а не перекрываются дописанными: Windows читает
// имена без учёта регистра, и «Temp» рядом с «TEMP» оставила бы выбор на волю
// порядка. Пустой dir оставляет окружение как есть.
func withTempEnv(env []string, dir string) []string {
	if dir == "" {
		return env
	}
	out := make([]string, 0, len(env)+3)
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "TEMP", "TMP", "TMPDIR":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TEMP="+dir, "TMP="+dir, "TMPDIR="+dir)
}

// childCommand — команда запуска TorrServer или плеера: временные файлы у неё
// в папке кэша, а не в системном %TEMP%. Папка берётся на каждый запуск —
// смена папки кэша в настройках действует без перезапуска демона.
func childCommand(path string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.Env = withTempEnv(os.Environ(), childTempDir())
	return cmd
}

// cleanChildTemp удаляет из своей папки временных файлов то, что не менялось
// дольше maxAge, и возвращает число удалённых записей. Папка без метки не
// трогается вовсе. Каталог судится по самой свежей записи внутри: время самого
// каталога меняют только записи первого уровня, и по нему удалился бы каталог,
// в глубине которого как раз пишут.
func cleanChildTemp(dir string, maxAge time.Duration, now time.Time) int {
	if _, err := os.Stat(filepath.Join(dir, childTempMarker)); err != nil {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, e := range entries {
		if e.Name() == childTempMarker {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if t := newestModTime(p); t.IsZero() || now.Sub(t) < maxAge {
			continue
		}
		// Занятый файл Windows удалить не даст — и не должна: им пользуются.
		if os.RemoveAll(p) == nil {
			removed++
		}
	}
	return removed
}

// newestModTime — время самой свежей записи в дереве p, включая сам p. Нулевое
// время — ничего прочитать не удалось.
func newestModTime(p string) time.Time {
	var newest time.Time
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return newest
}
