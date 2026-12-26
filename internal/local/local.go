// Package local is how RUSH's own test clients reach the network: only this
// machine, whatever an address or a name says.
package local

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"
)

// Target checks that base is this machine. The runners have no other target.
func Target(base string) (*url.URL, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("the target must look like http://127.0.0.1:8090")
	}
	if ip := net.ParseIP(u.Hostname()); u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("the target must be loopback")
	}
	u.Path = ""
	return u, nil
}

// Only refuses to connect anywhere else. Checking the URL is not enough: this
// looks at the address actually dialed.
func Only(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("refusing to connect to %s, this client only talks to this machine", address)
	}
	return nil
}

func Dial(ctx context.Context, network, address string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 5 * time.Second, Control: Only}).DialContext(ctx, network, address)
}

// Client uses at most so many connections, no proxy, and follows no redirect.
func Client(connections int, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout,
		Transport: &http.Transport{MaxConnsPerHost: connections, MaxIdleConnsPerHost: connections, MaxIdleConns: connections, DisableCompression: true, DialContext: Dial},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("the service must not redirect")
		},
	}
}
