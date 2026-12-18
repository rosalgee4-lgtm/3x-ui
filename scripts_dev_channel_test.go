package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// This fork publishes no dev-latest release, so both scripts must refuse it before any download.
func TestScriptsRefuseTheDevChannelBeforeDownloading(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("script regression requires a POSIX environment")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is required")
	}
	for _, tt := range []struct {
		name, script, function, setup, call, want string
	}{
		{"install dev-latest", "install.sh", "install_x-ui", "", "install_x-ui dev-latest", "本分支不提供开发版（dev-latest）"},
		{"install dev alias", "install.sh", "install_x-ui", "", "install_x-ui dev", "本分支不提供开发版（dev-latest）"},
		{"update to dev-latest", "update.sh", "update_x-ui", "XUI_UPDATE_TAG=dev-latest\n", "update_x-ui", "本分支不提供开发版（dev-latest）"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "x-ui"), 0o700); err != nil {
				t.Fatal(err)
			}
			// The updater reads the installed version before choosing what to download.
			if err := os.WriteFile(filepath.Join(dir, "x-ui", "x-ui"), []byte("#!/bin/bash\necho 3.12.2\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			driver := `red= green= yellow= blue= plain=
xui_folder="$TEST_ROOT/x-ui"
xui_service="$TEST_ROOT/systemd"
release=ubuntu
load_xui_env() { :; }
arch() { echo amd64; }
curl() { printf 'curl %s\n' "$*" >> "$TEST_ROOT/downloads"; }
fake_curl() { printf 'curl %s\n' "$*" >> "$TEST_ROOT/downloads"; }
curl_bin=fake_curl
pkill() { :; }
systemctl() { :; }
` + tt.setup
			if tt.script == "update.sh" {
				driver += scriptFunction(t, "update.sh", "_fail")
			}
			driver += scriptFunction(t, tt.script, tt.function) + tt.call + "\n"
			cmd := exec.Command(bash, "-c", driver)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "TEST_ROOT="+dir)
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tt.want) {
				t.Fatalf("err = %v, output:\n%s\nwant a refusal naming the missing dev channel", err, out)
			}
			if downloads, err := os.ReadFile(filepath.Join(dir, "downloads")); err == nil {
				t.Fatalf("the script downloaded before refusing:\n%s", downloads)
			}
		})
	}
}
