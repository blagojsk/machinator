//go:build ignore

// Command serve runs the test issuer for a browser drive: go run internal/oidc/oidctest/serve.go
package main

import (
	"flag"
	"fmt"
	"log"

	"github.com/blagojsk/machinator/internal/oidc/oidctest"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:9096", "loopback address of the issuer")
	flag.Parse()
	iss, err := oidctest.Listen(*listen)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("issuer %s\nclient id %s\nclient secret %s\n", iss.URL, iss.ClientID, iss.ClientSecret)
	select {}
}
