//go:build linux

// Package deploy menguji skrip deploy dengan systemd dan aplikasi tiruan.
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Versi aplikasi tiruan juga menjadi versi skema databasenya.
const app = `#!/bin/sh
version=@VERSION@ health=@HEALTH@
db=$DATA/arcdn.db
case "$1" in
config) [ $health != invalid ] || { echo "konfigurasi salah" >&2; exit 1; }
        echo "ARCDN_ADDR=127.0.0.1:8080"; echo "ARCDN_DATA_DIR=$DATA" ;;
serve)  if [ "$(head -c1 $db)" -lt $version ]; then echo "$version migrasi" >$db; fi
        echo $health >$DATA/health ;;
token)  [ "$(head -c1 $db)" -le $version ] ;;
esac
`

// Perintah sistem tiruan. systemd-run hanya membuang opsinya.
var stubs = map[string]string{
	"id":          "echo 0",
	"journalctl":  ":",
	"sleep":       ":",
	"systemd-run": `while [ "$1" != -- ]; do shift; done; shift; exec "$@"`,
	"systemctl": `echo "$1" >>$DATA/calls
[ "$1" = stop ] && echo mati >$DATA/health || $ARCDN_DIR/arcdn serve`,
	"curl": `[ "$(cat $DATA/health)" = ok ]`,
}

type server struct {
	t                    *testing.T
	root, bin, dir, data string
}

func newServer(t *testing.T) server {
	root := t.TempDir()
	s := server{t, root, filepath.Join(root, "bin"), filepath.Join(root, "opt"), filepath.Join(root, "data")}
	for _, d := range []string{s.bin, s.data} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range stubs {
		s.write(filepath.Join(s.bin, name), "#!/bin/sh\n"+body+"\n")
	}
	s.write(filepath.Join(s.data, "arcdn.db"), "1 asli\n")
	return s
}

func (s server) write(path, body string) {
	s.t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func (s server) read(path ...string) string {
	b, _ := os.ReadFile(filepath.Join(path...))
	return strings.TrimSpace(string(b))
}

func (s server) deploy(version, health string) (string, error) {
	s.t.Helper()
	release := filepath.Join(s.root, "rilis")
	s.write(release, strings.NewReplacer("@VERSION@", version, "@HEALTH@", health).Replace(app))
	cmd := exec.Command("bash", "deploy.sh", release)
	cmd.Env = append(os.Environ(), "PATH="+s.bin+":"+os.Getenv("PATH"), "DATA="+s.data, "ARCDN_DIR="+s.dir, "ARCDN_HEALTH_SECONDS=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (s server) running(version string) {
	s.t.Helper()
	if !strings.Contains(s.read(s.dir, "arcdn"), "version="+version+" ") || s.read(s.data, "health") != "ok" {
		s.t.Errorf("versi %s tidak berjalan sehat", version)
	}
	if _, err := os.Stat(filepath.Join(s.dir, "db-before")); err == nil {
		s.t.Error("salinan database tertinggal")
	}
}

func TestDeployAndRollback(t *testing.T) {
	s := newServer(t)
	if out, err := s.deploy("1", "ok"); err != nil {
		t.Fatalf("pemasangan pertama: %v\n%s", err, out)
	}
	s.running("1")

	// Rusak tanpa perubahan skema: data yang masuk selama deploy dipertahankan.
	if out, err := s.deploy("1", "sakit"); err == nil || !strings.Contains(out, "berjalan lagi") || strings.Contains(out, "skema") {
		t.Fatalf("rollback biasa: %v\n%s", err, out)
	}
	s.running("1")

	// Rusak setelah mengubah skema: database lama harus kembali.
	s.write(filepath.Join(s.data, "arcdn.db-wal"), "wal lama")
	if out, err := s.deploy("2", "sakit"); err == nil || !strings.Contains(out, "skema database sudah berubah") {
		t.Fatalf("rollback skema: %v\n%s", err, out)
	}
	s.running("1")
	if db, wal := s.read(s.data, "arcdn.db"), s.read(s.data, "arcdn.db-wal"); db != "1 asli" || wal != "wal lama" {
		t.Errorf("database tidak kembali: %q, %q", db, wal)
	}

	if out, err := s.deploy("2", "ok"); err != nil {
		t.Fatalf("update: %v\n%s", err, out)
	}
	s.running("2")
	if !strings.Contains(s.read(s.dir, "arcdn.previous"), "version=1 ") {
		t.Error("binary sebelumnya tidak disimpan")
	}
}

func TestInvalidReleaseDoesNotTouchServer(t *testing.T) {
	s := newServer(t)
	if out, err := s.deploy("1", "ok"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	before := s.read(s.data, "calls")
	if out, err := s.deploy("2", "invalid"); err == nil || !strings.Contains(out, "server tidak disentuh") {
		t.Fatalf("%v\n%s", err, out)
	}
	s.running("1")
	if after := s.read(s.data, "calls"); after != before {
		t.Errorf("systemctl dipanggil: %q", after)
	}
}
