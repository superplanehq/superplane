package egress

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const dnsMediaType = "application/dns-message"
const maxDNSMessage = 65535

// Use a fixed public endpoint so the host resolver and hosts file cannot affect public mode.
var internetDNS = publicDNS{
	url: "https://1.1.1.1/dns-query",
	client: &http.Client{
		Transport:     &http.Transport{ForceAttemptHTTP2: true, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	},
}

type publicDNS struct {
	url    string
	client *http.Client
}

func (d publicDNS) lookupNetIP(ctx context.Context, host string) ([]netip.Addr, error) {
	name, err := dnsmessage.NewName(host)
	if err != nil {
		return nil, err
	}
	var group sync.WaitGroup
	var ipv4 []netip.Addr
	var ipv4Err error
	group.Go(func() { ipv4, ipv4Err = d.lookup(ctx, name, dnsmessage.TypeA) })
	ipv6, ipv6Err := d.lookup(ctx, name, dnsmessage.TypeAAAA)
	group.Wait()
	if ipv4Err != nil {
		return nil, ipv4Err
	}
	if ipv6Err != nil {
		return nil, ipv6Err
	}
	return append(ipv4, ipv6...), nil
}

func (d publicDNS) lookup(ctx context.Context, name dnsmessage.Name, kind dnsmessage.Type) ([]netip.Addr, error) {
	question := dnsmessage.Question{Name: name, Type: kind, Class: dnsmessage.ClassINET}
	query := dnsmessage.Message{
		Header:    dnsmessage.Header{RecursionDesired: true},
		Questions: []dnsmessage.Question{question},
	}
	body, err := query.Pack()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", dnsMediaType)
	req.Header.Set("Accept", dnsMediaType)
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != dnsMediaType {
		return nil, fmt.Errorf("unexpected DNS response: HTTP %d", resp.StatusCode)
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxDNSMessage+1))
	if err != nil {
		return nil, err
	}
	var answer dnsmessage.Message
	if len(body) > maxDNSMessage || answer.Unpack(body) != nil || !answer.Response || answer.Truncated || answer.ID != query.ID ||
		len(answer.Questions) != 1 || answer.Questions[0] != question {
		return nil, fmt.Errorf("invalid DNS response")
	}
	if answer.RCode != dnsmessage.RCodeSuccess {
		return nil, fmt.Errorf("DNS response code %s", answer.RCode)
	}
	var addresses []netip.Addr
	for _, record := range answer.Answers {
		switch value := record.Body.(type) {
		case *dnsmessage.AResource:
			addresses = append(addresses, netip.AddrFrom4(value.A))
		case *dnsmessage.AAAAResource:
			addresses = append(addresses, netip.AddrFrom16(value.AAAA))
		}
	}
	return addresses, nil
}
