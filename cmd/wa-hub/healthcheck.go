package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

// healthcheck is the image's HEALTHCHECK: the final image has no wget.
func init() {
	commands["healthcheck"] = func(args []string) int {
		return runHealthcheck(os.Getenv, &http.Client{Timeout: 5 * time.Second})
	}
}

func runHealthcheck(getenv func(string) string, c *http.Client) int {
	res, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/livez", servePort(getenv)))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "livez answered %d\n", res.StatusCode)
		return 1
	}
	return 0
}
