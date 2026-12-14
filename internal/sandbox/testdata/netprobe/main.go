// Command netprobe is a test fixture for the Docker network integration test,
// not a product command, and calls no real provider.
//
//	netprobe serve ADDR      serve HTTP on ADDR, replying with the request's
//	                         path and the SHA-256 of the provider key it carried
//	netprobe dial ADDR...    try a TCP connection to each ADDR and print
//	                         "ADDR=reachable" or "ADDR=unreachable"
//	netprobe ipv6 IFACE...   print "IFACE disable_ipv6=V inet6=N" for each
//	                         interface: its IPv6 switch and address count
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 3 {
		log.Fatal("usage: netprobe serve ADDR | netprobe dial ADDR... | netprobe ipv6 IFACE...")
	}
	switch os.Args[1] {
	case "serve":
		log.Fatal(http.ListenAndServe(os.Args[2], http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get("X-Api-Key")
			if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
				key = bearer
			}
			sum := sha256.Sum256([]byte(key))
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"fake_upstream": true, "path": r.URL.Path, "key_sha256": hex.EncodeToString(sum[:])})
		})))
	case "dial":
		for _, addr := range os.Args[2:] {
			conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
			if err != nil {
				fmt.Printf("%s=unreachable\n", addr)
				continue
			}
			conn.Close()
			fmt.Printf("%s=reachable\n", addr)
		}
	case "ipv6":
		for _, name := range os.Args[2:] {
			iface, err := net.InterfaceByName(name)
			if err != nil {
				log.Fatal(err)
			}
			addrs, err := iface.Addrs()
			if err != nil {
				log.Fatal(err)
			}
			inet6 := 0
			for _, addr := range addrs {
				if ip, ok := addr.(*net.IPNet); ok && ip.IP.To4() == nil {
					inet6++
				}
			}
			disabled, err := os.ReadFile(filepath.Join("/proc/sys/net/ipv6/conf", name, "disable_ipv6"))
			if err != nil {
				log.Fatal(err)
			}
			fmt.Printf("%s disable_ipv6=%s inet6=%d\n", name, strings.TrimSpace(string(disabled)), inet6)
		}
	default:
		log.Fatal("unknown mode ", os.Args[1])
	}
}
