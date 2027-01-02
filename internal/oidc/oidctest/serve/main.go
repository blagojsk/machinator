// Command serve runs the test issuer for a browser drive: go run ./internal/oidc/oidctest/serve
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/blagojsk/machinator/v2/internal/oidc/oidctest"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run serves the issuer until the process is stopped, printing what the hub is configured with to out.
func run(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:9096", "loopback address of the issuer")
	if err := fs.Parse(args); err != nil {
		return err
	}
	iss, err := oidctest.Listen(*listen)
	if err != nil {
		return err
	}
	defer iss.Close()
	if _, err := fmt.Fprintf(out, "issuer %s\nclient id %s\nclient secret %s\n",
		iss.URL, iss.ClientID, iss.ClientSecret); err != nil {
		return err
	}
	select {}
}
