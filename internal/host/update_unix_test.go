//go:build linux || darwin

package host

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageAgent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent")
	for _, tc := range []struct {
		name, file     string
		kind           byte
		badHash, extra bool
	}{
		{"wrong checksum", "runrs-runr-agent", tar.TypeReg, true, false},
		{"unexpected path", "../runrs-runr-agent", tar.TypeReg, false, false},
		{"link", "runrs-runr-agent", tar.TypeSymlink, false, false},
		{"second entry", "runrs-runr-agent", tar.TypeReg, false, true},
		{"valid", "runrs-runr-agent", tar.TypeReg, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var data bytes.Buffer
			z := gzip.NewWriter(&data)
			w := tar.NewWriter(z)
			const content = "candidate"
			header := tar.Header{Name: tc.file, Typeflag: tc.kind, Size: int64(len(content))}
			if tc.kind == tar.TypeSymlink {
				header.Size, header.Linkname = 0, "target"
			}
			if err := w.WriteHeader(&header); err != nil {
				t.Fatal(err)
			}
			if header.Size > 0 {
				if _, err := w.Write([]byte(content)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.extra {
				if err := w.WriteHeader(&tar.Header{Name: "other"}); err != nil {
					t.Fatal(err)
				}
			}
			if w.Close() != nil || z.Close() != nil {
				t.Fatal("creating test archive")
			}
			digest := fmt.Sprintf("sha256:%x", sha256.Sum256(data.Bytes()))
			if tc.badHash {
				digest = "sha256:" + strings.Repeat("0", 64)
			}
			err := stageAgent(path, &data, digest)
			if tc.name != "valid" {
				files, _ := os.ReadDir(dir)
				if err == nil || len(files) != 0 {
					t.Fatalf("unsafe archive accepted or left files behind: %v, %v", err, files)
				}
				return
			}
			got, readErr := os.ReadFile(path)
			stat, statErr := os.Stat(path)
			if err != nil || readErr != nil || statErr != nil || string(got) != content || stat.Mode().Perm() != 0700 {
				t.Fatalf("staging failed: %v, %v, %v", err, readErr, statErr)
			}
		})
	}
}

// Run the test executable as a candidate, then invoke the original executable
// like the service manager would. A failed trial must boot the previous build.
func TestAgentUpdateBoot(t *testing.T) {
	if dir := os.Getenv("RR_TEST_AGENT_DIR"); dir != "" {
		u, err := openUpdater(dir, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := u.recoverTrial(); err != nil {
			t.Fatal(err)
		}
		if u.trial != "" && os.Getenv("RR_TEST_CONFIRM") == "yes" {
			if err := u.confirm(); err != nil {
				t.Fatal(err)
			}
		}
		fmt.Printf("boot %s trial %s report %s failed %t\n", filepath.Base(os.Args[0]), u.trial, u.report.ID, u.report.Failed)
		return
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	boot := func(path, confirm, want string) {
		t.Helper()
		cmd := exec.Command(path, "-test.run=^TestAgentUpdateBoot$")
		cmd.Env = append(os.Environ(), "RR_TEST_AGENT_DIR="+dir, "RR_TEST_CONFIRM="+confirm)
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), want) {
			t.Fatalf("wanted %q, got %s (%v)", want, out, err)
		}
	}
	stage := func(id string) string {
		t.Helper()
		path := filepath.Join(dir, "agent-"+id)
		if err := os.WriteFile(path, executable, 0700); err != nil {
			t.Fatal(err)
		}
		if err := atomicWrite(filepath.Join(dir, "agent-pending"), []byte(id)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first, second := strings.Repeat("a", 32), strings.Repeat("b", 32)
	boot(stage(first), "yes", "report "+first+" failed false")
	boot(program, "", "boot agent-"+first+" trial  report "+first)
	failed := stage(second)
	boot(failed, "no", "trial "+second+" report "+first)
	boot(program, "", "boot agent-"+first+" trial  report "+second+" failed true")
	if _, err := os.Stat(failed); !os.IsNotExist(err) {
		t.Fatal("failed candidate was not removed")
	}
	boot(program, "", "boot agent-"+first+" trial  report "+first)
}
