package main

// Временные файлы TorrServer, которого поднимает окно.
//
// Окно запускает TorrServer само, мимо демона, и без этого сервер получал бы
// системный %TEMP% — профиль пользователя на диске C:. Папка та же, что
// демон даёт своим дочерним программам, и выбирается тем же правилом
// (childtemp.go в корне проекта): подпапка tc-temp папки кэша, записанной в
// torrclient.json рядом с демоном. Чистит её демон при запуске. Модули у окна и
// демона разные, поэтому правило повторено здесь, а тест демона сверяет имена.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const (
	childTempName   = "tc-temp"
	childTempMarker = ".torrclient-temp"
)

// tsTempDir — созданная папка временных файлов для TorrServer. Пустая строка —
// не вышло (демон не найден, диск кэша отключён): сервер тогда запускается с
// системной папкой, как раньше, а не отказывается стартовать.
func tsTempDir() string {
	d := daemonPath()
	if d == "" {
		return ""
	}
	base := filepath.Dir(d)
	dir := childTempPathFor(base, readCacheFolder(filepath.Join(base, "torrclient.json")))
	if !ensureChildTempDir(dir) {
		return ""
	}
	return dir
}

// childTempPathFor — папка временных файлов при папке кэша cacheFolder из
// настроек демона, лежащего в daemonDir. Правило демона: пусто — каталог
// программы, относительный путь — от каталога программы.
func childTempPathFor(daemonDir, cacheFolder string) string {
	cacheFolder = strings.TrimSpace(cacheFolder)
	switch {
	case cacheFolder == "":
		cacheFolder = daemonDir
	case !filepath.IsAbs(cacheFolder):
		cacheFolder = filepath.Join(daemonDir, cacheFolder)
	}
	return filepath.Join(cacheFolder, childTempName)
}

// readCacheFolder читает из настроек демона только папку кэша. Файла нет или
// он не разбирается — пустая строка: демон в этом случае тоже берёт каталог
// программы.
func readCacheFolder(confPath string) string {
	b, err := os.ReadFile(confPath)
	if err != nil {
		return ""
	}
	var c struct {
		CacheFolder string `json:"cache_folder"`
	}
	if json.Unmarshal(b, &c) != nil {
		return ""
	}
	return c.CacheFolder
}

// ensureChildTempDir создаёт папку с меткой, как демон: метка ставится только
// при создании, и чистка не тронет совпавший по имени чужой каталог.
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
	_ = os.WriteFile(filepath.Join(dir, childTempMarker),
		[]byte("TorrClient: временные файлы TorrServer и плееров. Папку можно удалить целиком.\n"), 0o644)
	return true
}

// withTempEnv возвращает env, в котором TEMP, TMP и TMPDIR указывают на dir;
// прежние значения убираются в любом регистре имени. Пустой dir оставляет
// окружение как есть.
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
