package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/creack/pty"
)

// BenchmarkCLI includes process startup and uses the same binary for every case.
// Setup, history resets and picker teardown are outside the timed intervals.
func BenchmarkCLI(b *testing.B) {
	home := b.TempDir()
	bin := filepath.Join(home, "dragoon")
	installBinary(b, bin, []string{"CGO_ENABLED=0"}, "-trimpath")
	startup := func() error {
		cmd := exec.Command(bin, "--version")
		cmd.Env = benchmarkEnv(home)
		return cmd.Run()
	}
	// Let the OS validate the newly built executable before measuring warm starts.
	if err := startup(); err != nil {
		b.Fatal(err)
	}
	b.Run("Startup", func(b *testing.B) {
		for b.Loop() {
			if err := startup(); err != nil {
				b.Fatal(err)
			}
		}
	})

	for _, n := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("entries=%d", n), func(b *testing.B) {
			root := b.TempDir()
			env := benchmarkEnv(root)
			command := func(args ...string) *exec.Cmd {
				cmd := exec.Command(bin, args...)
				cmd.Env = env
				return cmd
			}

			data, mount, paths := seedHistory(b, bin, root, n)
			measure := func(b *testing.B, want string) {
				b.Run("Query", func(b *testing.B) {
					for b.Loop() {
						out, err := command("query", "project").Output()
						if err != nil || string(out) != want+"\n" {
							b.Fatalf("query: %v, got %q, want %q", err, out, want)
						}
					}
				})
				b.Run("FirstFrame", func(b *testing.B) {
					firstFrame(b, bin, env, want, "query", "-i")
				})
			}
			b.Run("Local", func(b *testing.B) {
				measure(b, paths[0])
				b.Run("FirstFrameAll", func(b *testing.B) {
					firstFrame(b, bin, env, paths[0], "query", "-ia")
				})
			})
			b.Run("MissingMount", func(b *testing.B) {
				if err := os.Rename(mount, mount+"-offline"); err != nil {
					b.Fatal(err)
				}
				measure(b, paths[n/2])
			})

			// Restore the original snapshot after every visit. With 10,000
			// one-visit entries, every measured add must include aging.
			add := func(b *testing.B) {
				saved := saveFiles(b, data)
				for b.Loop() {
					if err := command("add", "--", paths[n-1]).Run(); err != nil {
						b.Fatal(err)
					}
					b.StopTimer()
					for path, contents := range saved {
						if err := os.WriteFile(path, contents, 0600); err != nil {
							b.Fatal(err)
						}
					}
					b.StartTimer()
				}
			}
			b.Run("Add", add)
			if n == 10000 {
				if out, err := command("remove", "--", paths[0]).CombinedOutput(); err != nil {
					b.Fatalf("remove: %v\n%s", err, out)
				}
				b.Run("AddBelowThreshold", add)
			}
		})
	}
}

func benchmarkEnv(root string) []string {
	return []string{"HOME=" + root, "DRAGOON_DATA_DIR=" + root + "/data", "TERM=xterm-256color", "LANG=en_US.UTF-8"}
}

// Snapshot every history file so any build's storage format can be restored.
func saveFiles(b *testing.B, dir string) map[string][]byte {
	b.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		b.Fatal(err)
	}
	saved := make(map[string][]byte)
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if saved[path], err = os.ReadFile(path); err != nil {
			b.Fatal(err)
		}
	}
	return saved
}

// Seed through the binary's own import so the harness works with any build.
func seedHistory(b *testing.B, bin, root string, n int) (data, mount string, paths []string) {
	b.Helper()
	// The most recent half live under a directory we can rename to simulate an unmounted volume.
	// Permute the names to avoid feeding the sorter an already ranked list.
	mount = filepath.Join(root, "Volume")
	if err := os.Mkdir(mount, 0700); err != nil {
		b.Fatal(err)
	}
	paths = make([]string, n)
	var records bytes.Buffer
	now := time.Now().Unix()
	for i := range paths {
		parent := root
		if i < n/2 {
			parent = mount
		}
		paths[i] = filepath.Join(parent, fmt.Sprintf("Project-%05d", i*7919%n))
		if err := os.Mkdir(paths[i], 0700); err != nil {
			b.Fatal(err)
		}
		fmt.Fprintf(&records, "%d\t1\t%s\n", now-int64(i), paths[i])
	}
	source := filepath.Join(b.TempDir(), "db.txt")
	if err := os.WriteFile(source, records.Bytes(), 0600); err != nil {
		b.Fatal(err)
	}
	cmd := exec.Command(bin, "import", "zoxide", source)
	cmd.Env = benchmarkEnv(root)
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("import: %v\n%s", err, out)
	}
	return root + "/data", mount, paths
}

// Time through the footer of the first frame on a real controlling terminal.
// Accept the highlighted item after timing to verify stdout and the ranking.
func firstFrame(b *testing.B, bin string, env []string, want string, args ...string) {
	buf := make([]byte, 4096)
	for b.Loop() {
		ctx, cancel := context.WithTimeout(b.Context(), 10*time.Second)
		cmd := exec.CommandContext(ctx, bin, args...)
		var out, frame bytes.Buffer
		cmd.Env, cmd.Stdout = env, &out
		term, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 120})
		if err != nil {
			cancel()
			b.Fatal(err)
		}
		for !bytes.Contains(frame.Bytes(), []byte("Esc cancel")) {
			n, readErr := term.Read(buf)
			frame.Write(buf[:n])
			if readErr != nil {
				err = readErr
				break
			}
		}
		b.StopTimer()
		if err == nil {
			_, err = term.Write([]byte("\r"))
		}
		if err != nil {
			cancel()
		}
		// Drain terminal restoration output before waiting for the child to exit.
		io.Copy(io.Discard, term)
		waitErr := cmd.Wait()
		term.Close()
		cancel()
		if err != nil || waitErr != nil || out.String() != want+"\n" {
			b.Fatalf("picker: %v, exit: %v, stdout: %q, frame: %q", err, waitErr, out.String(), frame.String())
		}
		b.StartTimer()
	}
}
