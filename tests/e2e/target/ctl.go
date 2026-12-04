package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// ctlAddr is the control port of the mitm and hooks modes. It listens on the
// loopback interface of the container only; the test reaches it with
// "docker compose exec <service> /target ctl METHOD URL".
const ctlAddr = "127.0.0.1:8081"

// ctl sends one request to a control port and prints the answer.
func ctl(method, url string) int {
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		fmt.Fprintln(os.Stderr, "ctl: only the local control port")
		return 2
	}
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(os.Stdout, resp.Body)
	if resp.StatusCode/100 != 2 {
		fmt.Fprintf(os.Stderr, "ctl: HTTP %d\n", resp.StatusCode)
		return 1
	}
	return 0
}
