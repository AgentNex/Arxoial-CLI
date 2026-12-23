package main

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// configureTermuxResolver points Go's pure resolver at Termux's resolv.conf
// when /etc/resolv.conf is unavailable. Go's CGO-free resolver reads only
// /etc/resolv.conf; on Termux DNS lives in $PREFIX/etc/resolv.conf instead.
func configureTermuxResolver() {
	if _, err := os.Stat("/etc/resolv.conf"); err == nil {
		return
	}
	prefix := strings.TrimSpace(os.Getenv("PREFIX"))
	if prefix == "" {
		return
	}
	servers := nameserversFromFile(filepath.Join(prefix, "etc", "resolv.conf"))
	if len(servers) == 0 {
		return
	}
	dialer := &net.Dialer{}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var lastErr error
			for _, server := range servers {
				conn, err := dialer.DialContext(ctx, "udp", net.JoinHostPort(server, "53"))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
	}
}

func nameserversFromFile(path string) []string {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()

	var servers []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		if net.ParseIP(fields[1]) == nil {
			continue
		}
		servers = append(servers, fields[1])
	}
	return servers
}
