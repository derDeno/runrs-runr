package proxmox

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestGuestFileLock(t *testing.T) {
	for _, right := range []string{"removed", "wrong target", "no audit", "VM.GuestAgent.FileRead", "VM.GuestAgent.FileWrite", "VM.GuestAgent.Unrestricted"} {
		t.Run(right, func(t *testing.T) {
			client, _ := server(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("path") != "/vms/301" {
					t.Error("wrong VM")
				}
				rights := map[string]int{"VM.Audit": 0}
				target := "/vms/301"
				switch right {
				case "removed":
				case "wrong target":
					target = "/vms/302"
				case "no audit":
					delete(rights, "VM.Audit")
				default:
					rights[right] = 0
				}
				json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{target: rights}})
			})
			ok, err := client.GuestFilesLocked(t.Context(), 301)
			if ok != (right == "removed") || (err != nil) != (right == "wrong target" || right == "no audit") {
				t.Fatalf("locked=%v err=%v", ok, err)
			}
		})
	}
}
