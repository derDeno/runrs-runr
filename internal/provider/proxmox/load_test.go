package proxmox

import (
	"io"
	"net/http"
	"testing"
)

func TestNodeLoad(t *testing.T) {
	for _, body := range []string{
		`{"node":"n1","status":"offline","cpu":0.1,"mem":1,"maxcpu":4,"maxmem":8589934592}`,
		`{"node":"n1","status":"online","mem":1,"maxcpu":4,"maxmem":8589934592}`,
		`{"node":"n1","status":"online","cpu":2,"mem":1,"maxcpu":4,"maxmem":8589934592}`,
		`{"node":"n1","status":"online","cpu":0.2,"mem":9999999999,"maxcpu":4,"maxmem":8589934592}`,
	} {
		c, _ := server(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"data":[`+body+`]}`) })
		if _, err := c.NodeLoad(t.Context(), "n1"); err == nil {
			t.Fatal("invalid measurement", body)
		}
	}
}
