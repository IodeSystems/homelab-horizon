package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
)

// applySeedListenAddr restates the seeded child's listen-address rule from
// the jq merge program in hz_child_install_script.go:280:
//
//	.listen_addr = (if ((.listen_addr // "") == "" or .listen_addr == ":8080") then "127.0.0.1:8080" else .listen_addr end)
//
// An empty or ":8080" listen_addr becomes 127.0.0.1:8080; an explicit
// address is kept. The port is a parameter, not a constant in this helper,
// so a seeded fault is a call with "9090" rather than an edit to this file.
// The unmutated tie below calls it with childListenPort.
func applySeedListenAddr(doc map[string]any, port string) {
	raw, present := doc["listen_addr"]
	if !present {
		doc["listen_addr"] = "127.0.0.1:" + port
		return
	}
	if v, ok := raw.(string); ok && (v == "" || v == ":"+port) {
		doc["listen_addr"] = "127.0.0.1:" + port
	}
}

// runJQMergeProgram is runJQMerge with the jq program as a parameter, so a
// seeded fault can be run in-process against the same seed and current
// config without editing the script.
func runJQMergeProgram(t *testing.T, program string, seed apitypes.NestedChildSeed, current, svcToken string) []byte {
	t.Helper()
	jq, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("jq is not installed — the script's merge program was not run")
	}
	dir := t.TempDir()
	raw, _ := json.Marshal(seed)
	for name, body := range map[string]string{"seed.json": string(raw), "svc.token": svcToken + "\n", "current.json": current} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(jq, "--slurpfile", "seed", filepath.Join(dir, "seed.json"), "--rawfile", "tok", filepath.Join(dir, "svc.token"),
		program, filepath.Join(dir, "current.json"))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("jq merge: %v", err)
	}
	return out
}

// rawListenAddr reads listen_addr from raw merged JSON, without
// config.Load: Default()'s ":8080" must not mask a disagreement between
// the helper and the script's jq program.
func rawListenAddr(t *testing.T, out []byte) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("jq output is not JSON: %v\n%s", err, out)
	}
	v, _ := doc["listen_addr"].(string)
	return v
}

func helperListenAddr(t *testing.T, current, port string) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(current), &doc); err != nil {
		t.Fatalf("current %s is not JSON: %v", current, err)
	}
	applySeedListenAddr(doc, port)
	v, _ := doc["listen_addr"].(string)
	return v
}

// TestChildScriptListenAddrTie ties the Go restatement of the script's
// listen-address rule to the script's own jq program, on raw JSON, and
// proves the tie is sensitive by seeding both faults in-process: mutating
// the jq program's port and calling the helper with a different port.
// Each seeded-fault subtest passes only by detecting divergence, so a
// read-only reviewer can re-seed both faults with
// go test ./internal/server/ -run TestChildScriptListenAddrTie -count=1 -v.
func TestChildScriptListenAddrTie(t *testing.T) {
	seed := childSeed("redline-loadtest", "redline", "loadtest", "prod", "redline-loadtest", "http://10.100.0.1:8080")
	program := scriptJQMerge(t)
	cases := []struct {
		name, current, want, seededGo string
		seedable                       bool // empty or ":8080": the rule rewrites it
	}{
		// seededGo is what a constant change childListenPort 8080 -> 9090
		// would give: the port is used in both the trigger (":8080") and
		// the result, so ":8080" no longer triggers and stays as-is.
		{"empty", `{}`, "127.0.0.1:8080", "127.0.0.1:9090", true},
		{"default port", `{"listen_addr": ":8080"}`, "127.0.0.1:8080", ":8080", true},
		{"explicit address", `{"listen_addr": "10.0.0.5:9000"}`, "10.0.0.5:9000", "10.0.0.5:9000", false},
	}

	for _, tc := range cases {
		helperGot := helperListenAddr(t, tc.current, childListenPort)
		jqGot := rawListenAddr(t, runJQMergeProgram(t, program, seed, tc.current, "tok"))
		if helperGot != jqGot {
			t.Errorf("%s: helper gives %q, script jq gives %q — the restatement drifted from hz_child_install_script.go:280", tc.name, helperGot, jqGot)
		}
		if jqGot != tc.want {
			t.Errorf("%s: script jq gives %q, want %q", tc.name, jqGot, tc.want)
		}
	}

	t.Run("seeded jq port diverges", func(t *testing.T) {
		if strings.Count(program, "127.0.0.1:8080") == 0 {
			t.Fatal("instrument: the jq program does not contain 127.0.0.1:8080 to seed")
		}
		mutated := strings.ReplaceAll(program, "127.0.0.1:8080", "127.0.0.1:9090")
		if mutated == program || !strings.Contains(mutated, "127.0.0.1:9090") {
			t.Fatal("instrument: seeding the jq port did not change the program")
		}
		for _, tc := range cases {
			mutatedGot := rawListenAddr(t, runJQMergeProgram(t, mutated, seed, tc.current, "tok"))
			helperGot := helperListenAddr(t, tc.current, childListenPort)
			if tc.seedable {
				if mutatedGot == helperGot {
					t.Errorf("%s: seeded jq fault not detected: mutated jq and helper both give %q", tc.name, mutatedGot)
				}
				if mutatedGot != "127.0.0.1:9090" {
					t.Errorf("%s: seeded jq gives %q, want 127.0.0.1:9090", tc.name, mutatedGot)
				}
			} else if mutatedGot != helperGot {
				t.Errorf("%s: seeded jq port changed an explicit address: %q, want %q", tc.name, mutatedGot, helperGot)
			}
		}
	})

	t.Run("seeded Go port diverges", func(t *testing.T) {
		for _, tc := range cases {
			seededGot := helperListenAddr(t, tc.current, "9090")
			jqGot := rawListenAddr(t, runJQMergeProgram(t, program, seed, tc.current, "tok"))
			if seededGot != tc.seededGo {
				t.Errorf("%s: helper with 9090 gives %q, want %q", tc.name, seededGot, tc.seededGo)
			}
			if tc.seedable && seededGot == jqGot {
				t.Errorf("%s: seeded Go fault not detected: helper with 9090 and jq both give %q", tc.name, seededGot)
			}
		}
	})

	t.Run("enrol test inline copy still states the rule", func(t *testing.T) {
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			t.Fatal("runtime.Caller: no caller")
		}
		dir := filepath.Dir(file)
		enrol, err := os.ReadFile(filepath.Join(dir, "hz_child_install_script_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			`if v, _ := doc["listen_addr"].(string); v == "" || v == ":"+childListenPort {`,
			`doc["listen_addr"] = "127.0.0.1:" + childListenPort`,
		} {
			if !strings.Contains(string(enrol), want) {
				t.Errorf("TestEnrolSeedLoadsAsTheChildsConfig no longer states the rule: missing %q", want)
			}
		}
		bootstrap, err := os.ReadFile(filepath.Join(dir, "handlers_nested_bootstrap.go"))
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`const childListenPort = "([^"]+)"`).FindSubmatch(bootstrap)
		if m == nil {
			t.Fatal("childListenPort is not declared in handlers_nested_bootstrap.go")
		}
		jqPort := regexp.MustCompile(`"127\.0\.0\.1:(\d+)"`).FindSubmatch([]byte(program))
		if jqPort == nil {
			t.Fatal("the jq program does not state a 127.0.0.1 port")
		}
		if string(m[1]) != string(jqPort[1]) {
			t.Errorf("childListenPort is %q but the jq program seeds 127.0.0.1:%s", m[1], jqPort[1])
		}
	})
}
