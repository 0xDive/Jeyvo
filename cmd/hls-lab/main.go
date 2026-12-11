// hls-lab is a local deterministic test server; not part of the production recorder.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"

	"github.com/0xDive/jeyvo/internal/hlssim"
)

func main() {
	mode := flag.String("scenario", "ads", "clean|ads|gap|reconnect|profiles")
	fixture := flag.String("fixture", "internal/app/testdata/avc_aac.ts", "path to a sample MPEG-TS segment")
	alternate := flag.String("alternate", "internal/app/testdata/high_bframes.ts", "different codec profile sample")
	port := flag.Int("port", 8899, "127.0.0.1 port")
	flag.Parse()
	switch hlssim.Mode(*mode) {
	case hlssim.Clean, hlssim.Ads, hlssim.Drop, hlssim.Reconnect, hlssim.Profiles:
	default:
		log.Fatal("unknown scenario")
	}
	primary, err := os.ReadFile(*fixture)
	if err != nil {
		log.Fatal(err)
	}
	second, err := os.ReadFile(*alternate)
	if err != nil {
		log.Fatal(err)
	}
	sim := &hlssim.Server{Mode: hlssim.Mode(*mode), Segment: primary, Alternate: second}
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	log.Printf("HLS lab: http://%s/live.m3u8 (%s)", addr, *mode)
	log.Fatal(http.ListenAndServe(addr, sim.Handler()))
}
