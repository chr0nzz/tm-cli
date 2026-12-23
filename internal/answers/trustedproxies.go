package answers

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

const V1TrustedProxies = "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7,fe80::/10,100.64.0.0/10"

const (
	minProxyBits4 = 8
	minProxyBits6 = 16
)

func CheckProxyPrefix(p netip.Prefix) error {
	if !p.IsValid() {
		return errors.New("not an address or network")
	}
	if p.Bits() == 0 {
		return fmt.Errorf("%s would trust every address", p)
	}
	if p.Addr().Is4() && p.Bits() < minProxyBits4 {
		return fmt.Errorf("%s is too wide, use /%d or narrower", p, minProxyBits4)
	}
	if p.Addr().Is6() && p.Bits() < minProxyBits6 {
		return fmt.Errorf("%s is too wide, use /%d or narrower", p, minProxyBits6)
	}
	return nil
}

func parseProxy(entry string) (netip.Prefix, bool, error) {
	if entry == "*" {
		return netip.Prefix{}, false, errors.New("* would trust every address")
	}
	if strings.Contains(entry, "/") {
		p, err := netip.ParsePrefix(entry)
		if err != nil {
			return netip.Prefix{}, false, fmt.Errorf("%q is not an address or network", entry)
		}
		if p.Addr().Is4In6() {
			if p.Bits() < 96 {
				return netip.Prefix{}, false, fmt.Errorf("%s would trust every IPv4 address", p)
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), false, nil
	}
	addr, err := netip.ParseAddr(entry)
	if err != nil || addr.Zone() != "" {
		return netip.Prefix{}, false, fmt.Errorf("%q is not an address or network", entry)
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), true, nil
}

func ParseTrustedProxies(s string) (string, error) {
	return parseProxies(s, true)
}

func CheckTrustedProxies(s string) error {
	_, err := parseProxies(s, false)
	return err
}

func parseProxies(s string, strict bool) (string, error) {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		p, single, err := parseProxy(entry)
		if err != nil {
			return "", err
		}
		if strict {
			err = CheckProxyPrefix(p)
		} else if p.Bits() == 0 {
			err = fmt.Errorf("%s would trust every address", p)
		}
		if err != nil {
			return "", err
		}
		v := p.String()
		if single {
			v = p.Addr().String()
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return "", errors.New("enter at least one address or network")
	}
	return strings.Join(out, ","), nil
}
