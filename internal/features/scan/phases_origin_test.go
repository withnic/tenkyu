package scan

import (
	"errors"
	"strings"
	"testing"
)

func TestPhaseProgress(t *testing.T) {
	t.Run("total counts *.md directly under prompts/phases except README.md", func(t *testing.T) {
		root := Root{Path: `D:\work`, Environment: EnvironmentWindows, Key: `d:\work`}
		files := []DiscoveredFile{
			{RootRelPath: "p/prompts/phases/01_a.md"},
			{RootRelPath: "p/prompts/phases/02_B.MD"},
			{RootRelPath: "p/prompts/phases/readme.md"},
			{RootRelPath: "p/prompts/phases/notes.txt"},
			{RootRelPath: "p/prompts/phases/sub/03_c.md"},
			{RootRelPath: "p/prompts/phase0.md"},
			{RootRelPath: "p/Prompts/Phases/Completed.JSON", Size: 7, MtimeNS: 9},
		}
		projects, _ := ClassifyEntries(root, []string{"p"}, files)
		if len(projects) != 1 {
			t.Fatalf("projects = %+v", projects)
		}
		wt := projects[0].Worktrees[0]
		if strings.Join(wt.PhaseNames, ",") != "01_a,02_B" {
			t.Fatalf("PhaseNames = %v, want [01_a 02_B]", wt.PhaseNames)
		}
		if wt.PhasesCompleted == nil || wt.PhasesCompleted.Size != 7 || wt.PhasesCompleted.MtimeNS != 9 {
			t.Fatalf("PhasesCompleted = %+v", wt.PhasesCompleted)
		}
		for _, doc := range wt.Documents {
			if strings.HasPrefix(doc.RelativePath, "prompts/") {
				t.Fatalf("phase file indexed as document: %s", doc.RelativePath)
			}
		}

		wslRoot := Root{Path: `\\wsl.localhost\Ubuntu\w`, Environment: EnvironmentWSL2, Key: `wsl.localhost\ubuntu\w`}
		projects, _ = ClassifyEntries(wslRoot, []string{"p"}, files)
		wt = projects[0].Worktrees[0]
		if strings.Join(wt.PhaseNames, ",") != "01_a,readme" || wt.PhasesCompleted != nil {
			t.Fatalf("WSL PhaseNames = %v completed=%v; want case-sensitive [01_a readme] and no completed.json", wt.PhaseNames, wt.PhasesCompleted)
		}
	})

	t.Run("no phase files means no phases", func(t *testing.T) {
		root := Root{Path: `D:\work`, Environment: EnvironmentWindows, Key: `d:\work`}
		projects, _ := ClassifyEntries(root, []string{""}, []DiscoveredFile{
			{RootRelPath: "prompts/phases/README.md"},
			{RootRelPath: "prompts/phases/completed.json"},
		})
		wt := projects[0].Worktrees[0]
		if len(wt.PhaseNames) != 0 || wt.PhasesCompleted != nil {
			t.Fatalf("worktree = %+v, want no phases", wt)
		}
	})

	names := []string{"01_a", "02_b", "03_c"}
	cases := []struct {
		name    string
		raw     string
		env     Environment
		want    int
		wantErr bool
	}{
		{name: "completed with md only", raw: `{"version":1,"phases":{"01_a":{"status":"completed"},"02_b":{"status":"failed"},"99_gone":{"status":"completed"}}}`, want: 1},
		{name: "all completed", raw: `{"version":1,"phases":{"01_a":{"status":"completed"},"02_b":{"status":"completed"},"03_c":{"status":"completed","at":"x"}}}`, want: 3},
		{name: "BOM accepted", raw: "\ufeff" + `{"version":1,"phases":{"03_c":{"status":"completed"}}}`, want: 1},
		{name: "missing phases is zero", raw: `{"version":1}`, want: 0},
		{name: "windows folds case", raw: `{"version":1,"phases":{"01_A":{"status":"completed"}}}`, env: EnvironmentWindows, want: 1},
		{name: "wsl keeps case", raw: `{"version":1,"phases":{"01_A":{"status":"completed"}}}`, env: EnvironmentWSL2, want: 0},
		{name: "broken json", raw: `{"version":1,"phases":{`, wantErr: true},
		{name: "version 2", raw: `{"version":2,"phases":{"01_a":{"status":"completed"}}}`, wantErr: true},
		{name: "version missing", raw: `{"phases":{"01_a":{"status":"completed"}}}`, wantErr: true},
		{name: "version as string", raw: `{"version":"1","phases":{"01_a":{"status":"completed"}}}`, wantErr: true},
		{name: "phases as array", raw: `{"version":1,"phases":[{"status":"completed"}]}`, wantErr: true},
		{name: "status as number", raw: `{"version":1,"phases":{"01_a":{"status":1}}}`, wantErr: true},
		{name: "not utf-8", raw: "{\"version\":1,\"phases\":{\"\xff\":{\"status\":\"completed\"}}}", wantErr: true},
		{name: "over 1 MiB", raw: `{"version":1,"phases":{}}` + strings.Repeat(" ", int(MaxPhasesCompletedBytes)), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := tc.env
			if env == "" {
				env = EnvironmentWindows
			}
			got, err := CountCompletedPhases(names, []byte(tc.raw), env)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr && (got != 0 || !errors.Is(err, errPhasesCompletedInvalid)) {
				t.Fatalf("got %d, %v; want 0 and errPhasesCompletedInvalid", got, err)
			}
			if got != tc.want {
				t.Fatalf("completed = %d, want %d", got, tc.want)
			}
		})
	}

	t.Run("stamp changes with completed.json stat and with the phase set", func(t *testing.T) {
		file := &DiscoveredFile{MtimeNS: 10, Size: 20}
		base := FormatPhasesStamp(file, []string{"01_a", "02_b"}, EnvironmentWindows)
		if FormatPhasesStamp(file, []string{"02_B", "01_A"}, EnvironmentWindows) != base {
			t.Fatal("stamp must not depend on order or case on Windows")
		}
		for _, other := range []string{
			FormatPhasesStamp(&DiscoveredFile{MtimeNS: 11, Size: 20}, []string{"01_a", "02_b"}, EnvironmentWindows),
			FormatPhasesStamp(&DiscoveredFile{MtimeNS: 10, Size: 21}, []string{"01_a", "02_b"}, EnvironmentWindows),
			FormatPhasesStamp(file, []string{"01_a"}, EnvironmentWindows),
			FormatPhasesStamp(nil, []string{"01_a", "02_b"}, EnvironmentWindows),
		} {
			if other == base {
				t.Fatalf("stamp %q did not change", other)
			}
		}
	})
}

func TestNormalizeOriginURL(t *testing.T) {
	const token = "ghp_SECRETtoken123"
	cases := []struct {
		in   string
		want string
	}{
		{"https://github.com/acme/demo.git", "https://github.com/acme/demo"},
		{"https://github.com/acme/demo", "https://github.com/acme/demo"},
		{"https://github.com/acme/demo/", "https://github.com/acme/demo"},
		{"https://github.com/acme/demo.git/", "https://github.com/acme/demo"},
		{"https://user:" + token + "@github.com/acme/demo.git", "https://github.com/acme/demo"},
		{"https://" + token + "@GitHub.com/acme/demo", "https://github.com/acme/demo"},
		{"https://git.example.com:8443/group/sub/repo.git", "https://git.example.com:8443/group/sub/repo"},
		{"https://host/repo?access_token=" + token + "#frag", "https://host/repo"},
		{"HTTPS://host/repo", "https://host/repo"},
		{"http://user:pw@intranet.local/x/y.git", "http://intranet.local/x/y"},
		{"ssh://git@github.com/acme/demo.git", "https://github.com/acme/demo"},
		{"ssh://git@github.com:2222/acme/demo.git", "https://github.com/acme/demo"},
		{"ssh://[::1]:22/acme/demo", "https://[::1]/acme/demo"},
		{"git@github.com:acme/demo.git", "https://github.com/acme/demo"},
		{"github.com:acme/demo", "https://github.com/acme/demo"},
		{"user@host.example:/srv/repo.git", "https://host.example/srv/repo"},
	}
	for _, tc := range cases {
		got, ok := NormalizeOriginURL(tc.in)
		if !ok || got != tc.want {
			t.Errorf("NormalizeOriginURL(%q) = %q, %v; want %q", tc.in, got, ok, tc.want)
		}
		if strings.Contains(got, token) || strings.Contains(got, "user") || strings.Contains(got, "pw@") {
			t.Errorf("NormalizeOriginURL(%q) kept userinfo: %q", tc.in, got)
		}
	}

	rejected := []string{
		"",
		"/srv/git/repo.git",
		"./relative/repo",
		"../repo",
		`C:\repos\demo`,
		"C:/repos/demo",
		"c:repo",
		`\\server\share\repo`,
		"file:///srv/repo.git",
		"git://github.com/acme/demo.git",
		"ftp://host/repo",
		"javascript:alert(1)",
		"https:///acme/demo",
		"https://user@/acme/demo",
		"ssh://git@:22/acme/demo",
		"@:acme/demo",
		"https://github.com",
		"https://github.com/",
		"https://github.com/.git",
		"https://host:port/repo",
		"https://host:123456/repo",
		"https://ho st/repo",
		"https://host/re po",
		"https://host/repo\n",
		"https://host/re\x00po",
		"https://host/re\x7fpo",
		"https://host/re\tpo",
		"https://user:12/x@host/repo",
		"https://[zz]/repo",
		"https://[::1/repo",
		"https://ex<am>ple.com/repo",
		"https://" + strings.Repeat("a", MaxOriginURLLength) + ".com/repo",
		"https://host/" + strings.Repeat("p", MaxOriginURLLength),
	}
	for _, in := range rejected {
		if got, ok := NormalizeOriginURL(in); ok || got != "" {
			t.Errorf("NormalizeOriginURL(%q) = %q, %v; want no URL", in, got, ok)
		}
	}

	t.Run("2048 characters is the inclusive limit", func(t *testing.T) {
		prefix := "https://h/"
		exact := prefix + strings.Repeat("p", MaxOriginURLLength-len(prefix))
		if got, ok := NormalizeOriginURL(exact); !ok || len(got) != MaxOriginURLLength {
			t.Fatalf("len %d rejected: %v", len(exact), ok)
		}
		if _, ok := NormalizeOriginURL(exact + "p"); ok {
			t.Fatal("2049 characters must be rejected")
		}
	})
}

func TestParseOriginFromGitConfig(t *testing.T) {
	cases := []struct {
		name   string
		config string
		want   string
		wantOK bool
	}{
		{
			name: "origin url after other remote and comments",
			config: "[core]\n\tbare = false\n# url = https://comment.example/x\n[remote \"upstream\"]\n\turl = https://upstream.example/u/r.git\n" +
				"[remote \"origin\"]\n\t; url = https://semicolon.example/x\n\turl = git@github.com:acme/demo.git\n\turl = https://second.example/s/t\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n",
			want: "https://github.com/acme/demo", wantOK: true,
		},
		{
			name:   "BOM CRLF quoted value with trailing comment",
			config: "\ufeff[remote \"origin\"]\r\n\tURL = \"https://tok@example.com/a/b.git\" # note\r\n",
			want:   "https://example.com/a/b", wantOK: true,
		},
		{
			name:   "section name is case-insensitive",
			config: "[Remote \"origin\"]\n\turl = https://example.com/a/b\n",
			want:   "https://example.com/a/b", wantOK: true,
		},
		{
			name:   "subsection with different case is another remote",
			config: "[remote \"Origin\"]\n\turl = https://example.com/a/b\n",
		},
		{
			name:   "deprecated dotted subsection is not used",
			config: "[remote.origin]\n\turl = https://example.com/a/b\n",
		},
		{
			name:   "only other remotes",
			config: "[remote \"upstream\"]\n\turl = https://example.com/a/b\n",
		},
		{
			name:   "include and insteadOf are not followed",
			config: "[include]\n\tpath = other.config\n[url \"https://evil.example/\"]\n\tinsteadOf = https://github.com/\n[remote \"origin\"]\n\turl = /srv/local/repo.git\n",
		},
		{
			name:   "first url not normalizable means no URL",
			config: "[remote \"origin\"]\n\turl = file:///srv/repo.git\n\turl = https://example.com/a/b\n",
		},
		{
			name:   "key before any section fails closed",
			config: "url = https://example.com/a/b\n[remote \"origin\"]\n\turl = https://example.com/a/b\n",
		},
		{
			name:   "broken header fails closed",
			config: "[remote \"origin\n\turl = https://example.com/a/b\n",
		},
		{
			name:   "url without value",
			config: "[remote \"origin\"]\n\turl\n",
		},
		{
			name:   "unterminated quote",
			config: "[remote \"origin\"]\n\turl = \"https://example.com/a/b\n",
		},
		{
			name:   "over 64 KiB",
			config: "[remote \"origin\"]\n\turl = https://example.com/a/b\n#" + strings.Repeat("x", int(MaxOriginConfigBytes)),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseOriginFromGitConfig([]byte(tc.config))
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("ParseOriginFromGitConfig = %q, %v; want %q, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}

	t.Run("64 KiB is the inclusive limit", func(t *testing.T) {
		head := "[remote \"origin\"]\n\turl = https://example.com/a/b\n#"
		exact := head + strings.Repeat("x", int(MaxOriginConfigBytes)-len(head))
		if got, ok := ParseOriginFromGitConfig([]byte(exact)); !ok || got != "https://example.com/a/b" {
			t.Fatalf("exact limit = %q, %v", got, ok)
		}
	})
}

func TestParseReifuMetadataPreset(t *testing.T) {
	cases := map[string]string{
		`{"project":{"preset":"  minimal  "}}`:                                   "minimal",
		`{"project":{"preset":"` + strings.Repeat("あ", MaxPresetRunes) + `"}}`:   strings.Repeat("あ", MaxPresetRunes),
		`{"project":{"preset":"` + strings.Repeat("a", MaxPresetRunes+1) + `"}}`: "",
		`{"project":{"preset":"a\u0007b"}}`:                                      "",
		`{"project":{"preset":"   "}}`:                                           "",
		`{"project":{"preset":3}}`:                                               "",
		`{"project":{"preset":null}}`:                                            "",
		`{"project":{"name":"x"}}`:                                               "",
	}
	for raw, want := range cases {
		meta, err := ParseReifuMetadata([]byte(raw))
		if err != nil {
			t.Fatalf("ParseReifuMetadata(%s): %v", raw, err)
		}
		if meta.Preset != want {
			t.Fatalf("preset of %s = %q, want %q", raw, meta.Preset, want)
		}
	}
}
