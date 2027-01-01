package main

import (
	"crypto/tls"
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/derDeno/runrs-runr/internal/cache"
)

func main() {
	dir := flag.String("data", "/data", "persistent cache directory")
	download := flag.String("download", ":8443", "private runner listener")
	admin := flag.String("admin", ":9443", "private controller listener")
	cert := flag.String("cert", "/tls/tls.crt", "TLS certificate")
	key := flag.String("key", "/tls/tls.key", "TLS key")
	flag.Parse()
	token := strings.TrimSpace(os.Getenv("RUNRS_CACHE_TOKEN"))
	if len(token) < 32 {
		log.Fatal("RUNRS_CACHE_TOKEN must contain at least 32 characters")
	}
	s, err := cache.OpenService(*dir, os.Getenv("RUNRS_CACHE_ORIGIN"), os.Getenv("RUNRS_CACHE_CATALOG"))
	if err != nil {
		log.Fatal(err)
	}
	serve := func(addr string, h http.Handler) {
		server := http.Server{
			Addr: addr, Handler: h,
			ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
			WriteTimeout: 40 * time.Minute, IdleTimeout: 30 * time.Second,
			TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		}
		log.Fatal(server.ListenAndServeTLS(*cert, *key))
	}
	go serve(*admin, s.Management(token))
	go serve(*download, http.HandlerFunc(s.Download))
	for range time.Tick(time.Minute) {
		s.Clean()
	}
}
