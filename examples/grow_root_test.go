package examples

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Only expose read-only text utilities. Both disk tools and the device tree
// are simulated, even when the tests run as root.
func TestGrowRoot(t *testing.T) {
	src, err := os.ReadFile("runrs-grow-root.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"grow", "full", "following", "unchanged", "smallfs", "wrongmount", "held"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			for _, path := range []string{"bin", "vda/vda1/holders", "vda/vda2"} {
				if err := os.MkdirAll(filepath.Join(dir, path), 0755); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"dirname", "basename", "cat", "ls", "awk"} {
				tool, err := exec.LookPath(name)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.Symlink(tool, filepath.Join(dir, "bin", name)); err != nil {
					t.Fatal(err)
				}
			}
			files := map[string]string{"vda/size": "8388608", "vda/vda1/partition": "1", "vda/vda1/start": "2048", "vda/vda1/size": "4194304", "vda1": ""}
			switch mode {
			case "full":
				files["vda/vda1/size"] = "8386560"
			case "following":
				files["vda/vda2/start"] = "5000000"
			case "held":
				files["vda/vda1/holders/dm-0"] = ""
			}
			for path, value := range files {
				if err := os.WriteFile(filepath.Join(dir, path), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.NewReplacer("/usr/sbin:/usr/bin:/sbin:/bin", "$PWD/bin", "$EUID", "0", "/dev/$name", "$PWD/$name", "-b $root && -b $device", "-f $root && -d $device", "/run/runrs-root/geometry", "geometry").Replace(string(src))
			cmd := exec.Command("/bin/bash", "-c", `
systemd-detect-virt(){ echo kvm; }
findmnt(){
 if [[ $3 == FSTYPE ]]; then echo ext4
 elif [[ $MODE == wrongmount && $5 != / ]]; then echo 8:2
 else echo 8:1; fi
}
readlink(){ echo "$PWD/vda/vda1"; }
lsblk(){ echo 8:1; }
blockdev(){ echo 512; }
growpart(){
 [[ $1 == "$PWD/vda" && $2 == 1 ]] || exit 1
 echo grow
 if [[ $MODE != unchanged ]]; then echo 8386560 > "$part/size"; fi
}
udevadm(){ :; }
resize2fs(){ [[ $1 == "$PWD/vda1" ]] || exit 1; echo resize; }
dumpe2fs(){
 if [[ $MODE == smallfs ]]; then echo 'Block count: 10'; else echo 'Block count: 1048320'; fi
 echo 'Block size: 4096'
}
`+script)
			cmd.Dir = dir
			cmd.Env = []string{"MODE=" + mode}
			out, err := cmd.CombinedOutput()
			data, readErr := os.ReadFile(filepath.Join(dir, "geometry"))
			if mode == "grow" || mode == "full" {
				if err != nil || string(data) != "8:1 4294967296 1048576 4293918720 4293918720\n" || strings.Contains(string(out), "grow") != (mode == "grow") {
					t.Fatal(err, string(out), string(data))
				}
			} else if err == nil || !os.IsNotExist(readErr) || mode != "smallfs" && strings.Contains(string(out), "resize") || mode != "unchanged" && mode != "smallfs" && strings.Contains(string(out), "grow") {
				t.Fatal(err, string(out))
			}
		})
	}
}
