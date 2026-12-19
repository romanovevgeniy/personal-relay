package main

import (
	"bufio"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testGuide(input string) (*guide, *strings.Builder) {
	var output strings.Builder
	return &guide{in: bufio.NewReader(strings.NewReader(input)), out: &output}, &output
}

func TestGuidePlanRetriesAndEdits(t *testing.T) {
	dir := t.TempDir()
	g, out := testGuide(strings.Join([]string{
		dir, "https://host", "vps.example.com", "ubuntu", "65536", "2222", "p-bad", "work", "3", "2",
		"", "new.example.com", "", "", "", "", "1", "",
	}, "\n"))
	args, err := g.plan(nil, dir)
	want := []string{"--host", "new.example.com", "--user", "ubuntu", "--port", "2222", "--project", dir, "--name", "work", "--mode", "both"}
	if err != nil || !slices.Equal(args, want) {
		t.Fatalf("plan: %v %v", args, err)
	}
	for _, label := range []string{"65535", "Например", "Проверьте настройки", "Оба способа"} {
		if !strings.Contains(out.String(), label) {
			t.Errorf("missing %q", label)
		}
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Fatal("plain mode emitted escape sequences")
	}
}

func TestGuideRequiresExplicitConfirmation(t *testing.T) {
	for _, input := range []string{"\n", "no\n", "нет\n", "/q\n", "", "1\n"} {
		g, _ := testGuide(input)
		if !errors.Is(g.confirm("Установить?", "Install?"), errMenuExit) {
			t.Fatal("accepted", input)
		}
	}
	for _, input := range []string{"да\n", "yes\n"} {
		g, _ := testGuide(input)
		if err := g.confirm("Установить?", "Install?"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGuideLanguageAndLoginDefaults(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")
	g, _ := testGuide("2\n")
	if err := g.language(root, true); err != nil {
		t.Fatal(err)
	}
	g, out := testGuide("\n\n\n")
	if err := g.language(root, true); err != nil || !g.english {
		t.Fatal("language not restored")
	}
	key, sudo, save, err := g.login("ubuntu", true)
	if err != nil || key != "" || sudo || save || !strings.Contains(out.String(), "Server password") {
		t.Fatal("login defaults")
	}
}

func TestGuideHost(t *testing.T) {
	for _, s := range []string{"vps.example.com", "192.0.2.1", "2001:db8::1"} {
		if !validHost(s) {
			t.Error(s)
		}
	}
	for _, s := range []string{"", "user@host", "http://server", "host:22", "bad host", "999.0.0.0", "0.0.0.0", "-bad"} {
		if validHost(s) {
			t.Error(s)
		}
	}
}

func TestGuideFirstMenuLanguageAndExit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")
	g, out := testGuide("2\n2\n3\n")
	if err := g.home(root, false); err != nil {
		t.Fatal(err)
	}
	if !g.english || !strings.Contains(out.String(), "2  Русский / English") || !strings.Contains(out.String(), "3  Exit") {
		t.Fatal(out.String())
	}
}
