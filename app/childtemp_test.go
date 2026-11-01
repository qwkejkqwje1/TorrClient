package main

// Проверки выбора папки временных файлов для TorrServer, которого поднимает
// окно. Правило обязано совпадать с правилом демона: иначе сервер писал бы в
// одну папку, а демон чистил бы другую.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Папка кэша из настроек: пусто — каталог демона, относительный путь — от
// него же, абсолютный — как есть.
func TestChildTempPathForFollowsDaemonCacheFolder(t *testing.T) {
	cases := []struct{ cache, want string }{
		{"", `D:\TorrClient\tc-temp`},
		{"   ", `D:\TorrClient\tc-temp`},
		{"cache", `D:\TorrClient\cache\tc-temp`},
		{`E:\Cache`, `E:\Cache\tc-temp`},
	}
	for _, c := range cases {
		if got := childTempPathFor(`D:\TorrClient`, c.cache); got != c.want {
			t.Errorf("кэш %q: %q, ожидалось %q", c.cache, got, c.want)
		}
	}
}

// Из настроек берётся только папка кэша; нет файла или он битый — пусто, как
// у демона, который в этом случае берёт каталог программы.
func TestReadCacheFolder(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.json")
	if err := os.WriteFile(good, []byte(`{"cache_folder":"E:\\Cache","data_folder":"D:\\Data"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readCacheFolder(good); got != `E:\Cache` {
		t.Errorf("папка кэша %q", got)
	}
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(`{"cache_folder":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readCacheFolder(broken); got != "" {
		t.Errorf("из битого файла прочитано %q", got)
	}
	if got := readCacheFolder(filepath.Join(dir, "missing.json")); got != "" {
		t.Errorf("из несуществующего файла прочитано %q", got)
	}
}

// Прежние TEMP/TMP убираются в любом регистре, новые стоят по одному разу.
func TestWithTempEnvReplacesTempVariables(t *testing.T) {
	env := []string{`Path=C:\Windows`, `TEMP=C:\Users\u\AppData\Local\Temp`, `tmp=C:\x`, `=C:=C:\TorrClient`}
	got := withTempEnv(env, `D:\TorrClient\tc-temp`)
	joined := "|" + strings.Join(got, "|") + "|"
	for _, want := range []string{`|TEMP=D:\TorrClient\tc-temp|`, `|TMP=D:\TorrClient\tc-temp|`, `|Path=C:\Windows|`, `|=C:=C:\TorrClient|`} {
		if !strings.Contains(joined, want) {
			t.Errorf("нет %q в %q", want, got)
		}
	}
	if strings.Contains(joined, `AppData\Local\Temp`) || strings.Contains(joined, `|tmp=`) {
		t.Errorf("прежняя временная папка осталась: %q", got)
	}
	if got := withTempEnv(env, ""); len(got) != len(env) {
		t.Errorf("без папки окружение изменилось: %q", got)
	}
}

// Метка ставится только созданной папке: существующая чужая её не получает.
func TestEnsureChildTempDirMarksOnlyItsOwnFolder(t *testing.T) {
	root := t.TempDir()
	own := filepath.Join(root, "cache", childTempName)
	if !ensureChildTempDir(own) {
		t.Fatal("папка не создалась")
	}
	if _, err := os.Stat(filepath.Join(own, childTempMarker)); err != nil {
		t.Errorf("метки нет: %v", err)
	}
	if !ensureChildTempDir(root) {
		t.Error("существующая папка отвергнута")
	}
	if _, err := os.Stat(filepath.Join(root, childTempMarker)); err == nil {
		t.Error("чужой папке поставлена метка")
	}
}
