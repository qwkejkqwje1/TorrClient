package main

// Проверки папки временных файлов дочерних программ. Ошибка здесь стоит
// дорого в обе стороны: не та переменная — и TorrServer с плеерами снова пишут
// на диск C; не та папка в чистке — и удаляются чужие файлы.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// envValues — все значения переменной name в env, без учёта регистра имени.
func envValues(env []string, name string) []string {
	var out []string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, name) {
			out = append(out, v)
		}
	}
	return out
}

// Прежние TEMP/TMP убираются в любом регистре, остальное окружение — как было,
// включая скрытые переменные Windows вида «=C:=C:\…».
func TestWithTempEnvReplacesTempVariables(t *testing.T) {
	env := []string{
		`PATH=C:\Windows`,
		`TEMP=C:\Users\u\AppData\Local\Temp`,
		`tmp=C:\Users\u\AppData\Local\Temp`,
		`TMPDIR=/tmp`,
		`=C:=C:\TorrClient`,
		`SYSTEMROOT=C:\Windows`,
	}
	dir := `D:\TorrClient\` + childTempName
	got := withTempEnv(env, dir)
	for _, name := range []string{"TEMP", "TMP", "TMPDIR"} {
		if v := envValues(got, name); len(v) != 1 || v[0] != dir {
			t.Errorf("%s = %q, ожидалось одно значение %q", name, v, dir)
		}
	}
	for _, keep := range []string{`PATH=C:\Windows`, `=C:=C:\TorrClient`, `SYSTEMROOT=C:\Windows`} {
		found := false
		for _, kv := range got {
			found = found || kv == keep
		}
		if !found {
			t.Errorf("пропала переменная %q", keep)
		}
	}
	if len(got) != 6 {
		t.Errorf("переменных %d, ожидалось 6: %q", len(got), got)
	}
}

// Папку создать не удалось — программа запускается с системной, как раньше.
func TestWithTempEnvWithoutFolderKeepsEnvironment(t *testing.T) {
	env := []string{"TEMP=x", "PATH=y"}
	if got := withTempEnv(env, ""); strings.Join(got, "|") != "TEMP=x|PATH=y" {
		t.Fatalf("окружение изменилось: %q", got)
	}
}

// Команда TorrServer и плеера получает папку внутри папки кэша — и папка эта
// создана с меткой, то есть будет чиститься.
func TestChildCommandPutsTempIntoCacheFolder(t *testing.T) {
	cache, _ := useStorageDirs(t)
	cmd := childCommand("player.exe", "--fullscreen")
	want := filepath.Join(cache, childTempName)
	for _, name := range []string{"TEMP", "TMP"} {
		if v := envValues(cmd.Env, name); len(v) != 1 || v[0] != want {
			t.Errorf("%s = %q, ожидалось %q", name, v, want)
		}
	}
	if _, err := os.Stat(filepath.Join(want, childTempMarker)); err != nil {
		t.Errorf("метки своей папки нет: %v", err)
	}
	if len(cmd.Args) != 2 || cmd.Args[1] != "--fullscreen" {
		t.Errorf("аргументы потерялись: %q", cmd.Args)
	}
}

// Метка ставится только той папке, которую создали сами. Совпавшая по имени
// чужая остаётся без метки, а файл на месте папки — не папка вовсе.
func TestEnsureChildTempDirMarksOnlyItsOwnFolder(t *testing.T) {
	root := t.TempDir()
	own := filepath.Join(root, "own", childTempName)
	if !ensureChildTempDir(own) {
		t.Fatal("своя папка не создалась")
	}
	if _, err := os.Stat(filepath.Join(own, childTempMarker)); err != nil {
		t.Errorf("у созданной папки нет метки: %v", err)
	}
	foreign := filepath.Join(root, "foreign")
	if err := os.Mkdir(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	if !ensureChildTempDir(foreign) {
		t.Error("существующая папка отвергнута")
	}
	if _, err := os.Stat(filepath.Join(foreign, childTempMarker)); err == nil {
		t.Error("чужой папке поставлена метка — её начали бы чистить")
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if ensureChildTempDir(file) {
		t.Error("файл принят за папку")
	}
}

// touch создаёт файл и ставит ему время изменения.
func touch(t *testing.T, p string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

// Уходит только залежавшееся. Каталог со старым временем, в глубине которого
// свежий файл, остаётся: им ещё пользуются. Метка не удаляется никогда.
func TestCleanChildTempRemovesOnlyStaleEntries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), childTempName)
	if !ensureChildTempDir(dir) {
		t.Fatal("папка не создалась")
	}
	now := time.Now()
	old := now.Add(-3 * childTempMaxAge)
	touch(t, filepath.Join(dir, "old.tmp"), old)
	touch(t, filepath.Join(dir, "fresh.tmp"), now)
	touch(t, filepath.Join(dir, "olddir", "a", "b.tmp"), old)
	touch(t, filepath.Join(dir, "busydir", "a", "b.tmp"), now)
	for _, d := range []string{"olddir/a", "olddir", "busydir/a", "busydir"} {
		if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(d)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(dir, childTempMarker), old, old); err != nil {
		t.Fatal(err)
	}

	if n := cleanChildTemp(dir, childTempMaxAge, now); n != 2 {
		t.Errorf("удалено %d записей, ожидалось 2", n)
	}
	for _, gone := range []string{"old.tmp", "olddir"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); err == nil {
			t.Errorf("залежавшееся осталось: %s", gone)
		}
	}
	for _, kept := range []string{"fresh.tmp", "busydir/a/b.tmp", childTempMarker} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(kept))); err != nil {
			t.Errorf("удалено нужное: %s", kept)
		}
	}
}

// Папка без метки не своя: даже залежавшееся в ней не трогается.
func TestCleanChildTempLeavesForeignFolderAlone(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-3 * childTempMaxAge)
	touch(t, filepath.Join(dir, "notes.txt"), old)
	if n := cleanChildTemp(dir, childTempMaxAge, time.Now()); n != 0 {
		t.Errorf("в чужой папке удалено %d записей", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.txt")); err != nil {
		t.Error("удалён чужой файл")
	}
	if n := cleanChildTemp(filepath.Join(dir, "missing"), childTempMaxAge, time.Now()); n != 0 {
		t.Errorf("в несуществующей папке «удалено» %d", n)
	}
}

// Окно поднимает TorrServer само и выбирает папку своим кодом, в другом модуле.
// Имена обязаны совпадать: иначе сервер писал бы в одну папку, а чистилась бы
// другая.
func TestDesktopChildTempMatchesDaemon(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("app", "childtemp.go"))
	if err != nil {
		t.Fatalf("app/childtemp.go: %v", err)
	}
	for name, want := range map[string]string{"childTempName": childTempName, "childTempMarker": childTempMarker} {
		m := regexp.MustCompile(name + `\s*=\s*"([^"]*)"`).FindSubmatch(src)
		if m == nil || string(m[1]) != want {
			t.Errorf("в окне %s не совпадает с демоном (%q)", name, want)
		}
	}
}
