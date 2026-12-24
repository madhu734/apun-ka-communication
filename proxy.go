package main

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	proxyproto "github.com/pires/go-proxyproto"
	"github.com/pocketbase/pocketbase/core"
)

// Traefik can move after Docker restarts. Resolve off the accept path and
// fail closed on lookup errors. Never trust an entire shared bridge by default.
func trustedProxyPolicy(app core.App, host, cidr string) (proxyproto.ConnPolicyFunc, error) {
	var trusted atomic.Value
	if host == "" {
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			return nil, err
		}
		trusted.Store([]netip.Prefix{prefix})
	} else {
		ctx, cancel := context.WithCancel(context.Background())
		app.OnTerminate().BindFunc(func(e *core.TerminateEvent) error { cancel(); return e.Next() })
		refresh := func() {
			lookup, stop := context.WithTimeout(ctx, 2*time.Second)
			defer stop()
			ips, err := net.DefaultResolver.LookupNetIP(lookup, "ip", host)
			var prefixes []netip.Prefix
			if err != nil {
				app.Logger().Warn("Proxy DNS lookup failed", "error", err)
			} else {
				for _, ip := range ips {
					ip = ip.Unmap()
					prefixes = append(prefixes, netip.PrefixFrom(ip, ip.BitLen()))
				}
			}
			trusted.Store(prefixes)
		}
		refresh()
		go func() {
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					refresh()
				}
			}
		}()
	}
	return func(opts proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
		if addr, ok := opts.Upstream.(*net.TCPAddr); ok {
			for _, prefix := range trusted.Load().([]netip.Prefix) {
				if prefix.Contains(addr.AddrPort().Addr().Unmap()) {
					return proxyproto.USE, nil
				}
			}
		}
		return proxyproto.REJECT, nil
	}, nil
}
