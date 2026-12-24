package mcp

import "testing"

func TestResourceMatchesEndpoint(t *testing.T) {
	t.Parallel()
	const origin = "https://mcp.example.com"
	const endpoint = origin + "/team/mcp"
	for _, test := range []struct {
		name, resource, endpoint string
		match                    bool
	}{
		{"exact", endpoint, endpoint, true},
		{"trailing slash", endpoint + "/", endpoint, true},
		{"default port and case", "HTTPS://MCP.EXAMPLE.COM:443/team/mcp", endpoint, true},
		{"zero-padded default port", origin + "/team", origin + ":0443/team/mcp", true},
		{"different port", origin + ":8443/team/mcp", endpoint, false},
		{"same non-default port", origin + ":8443/team", origin + ":8443/team/mcp", true},
		{"ancestor", origin + "/team/", endpoint, true},
		{"origin only", origin, endpoint, true},
		{"origin with slash", origin + "/", endpoint, true},
		{"sibling prefix", origin + "/tea", endpoint, false},
		{"sibling path", origin + "/team/other", endpoint, false},
		{"child resource", endpoint + "/tools", endpoint, false},
		{"path case", origin + "/Team", endpoint, false},
		{"escaped path", origin + "/%74eam", endpoint, false},
		{"subdomain", "https://sub.mcp.example.com/team/mcp", endpoint, false},
		{"distinct IDNA host", "https://ſervice.example/mcp", "https://service.example/mcp", false},
		{"missing resource", "", endpoint, false},
		{"configured endpoint whitespace", origin + "/team", " \t" + endpoint + " \n", true},
		{"advertised resource whitespace", endpoint + "?tenant=1 ", endpoint + "?tenant=1 ", false},
		{"non-HTTPS", "http://mcp.example.com/team/mcp", endpoint, false},
		{"non-HTTPS endpoint", origin, "http://mcp.example.com/team/mcp", false},
		{"invalid escape", origin + "/%zz", endpoint, false},
		{"invalid port", origin + ":oops/team/mcp", endpoint, false},
		{"out of range port", origin + ":65536", origin + ":65536/team/mcp", false},
		{"empty port", origin + ":", endpoint, false},
		{"bracketed DNS host", "https://[mcp.example.com]/team/mcp", endpoint, false},
		{"IPv6 host case", "https://[2001:DB8::1]:443/", "https://[2001:db8::1]/mcp", true},
		{"equivalent IPv6 spellings", "https://[2001:db8::1]/team", "https://[2001:0db8:0:0:0:0:0:1]/team/mcp", true},
		{"different IPv6 addresses", "https://[2001:db8::1]/team", "https://[2001:db8::2]/team/mcp", false},
		{"IPv6 zone case", "https://[2001:db8::1%25Zone]/", "https://[2001:db8::1%25zone]/mcp", false},
		{"missing host", "https:///team/mcp", endpoint, false},
		{"relative", "/team/mcp", endpoint, false},
		{"userinfo", "https://user@mcp.example.com/team/mcp", endpoint, false},
		{"fragment", endpoint + "#tools", endpoint, false},
		{"empty fragment", endpoint + "#", endpoint, false},
		{"resource dot segment", origin + "/team/.", endpoint, false},
		{"endpoint dot segment", origin + "/team", origin + "/team/../mcp", false},
		{"resource encoded slash", origin + "/team%2Fmcp", endpoint, false},
		{"endpoint encoded slash", origin, origin + "/team%2fmcp", false},
		{"resource encoded dot", origin + "/team%2e", endpoint, false},
		{"endpoint encoded dot", origin, origin + "/team/%2E/mcp", false},
		{"endpoint query ignored", origin + "/team", endpoint + "?tenant=1", true},
		{"query matches exactly", origin + "/team?b=%2f&a=2", endpoint + "?b=%2f&a=2", true},
		{"query order matters", origin + "/team?b=1&a=2", endpoint + "?a=2&b=1", false},
		{"query escape matters", origin + "/team?b=%2f", endpoint + "?b=/", false},
		{"missing endpoint query", origin + "/team?tenant=1", endpoint, false},
		{"explicit empty query", origin + "/team?", endpoint, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := ResourceMatchesEndpoint(test.resource, test.endpoint); got != test.match {
				t.Errorf("ResourceMatchesEndpoint(%q, %q) = %v, want %v", test.resource, test.endpoint, got, test.match)
			}
		})
	}
}

func TestValidatePublicHTTPSURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "public https", raw: "https://api.mobbin.com/mcp"},
		{name: "empty", raw: "", wantErr: true},
		{name: "http", raw: "http://api.mobbin.com/mcp", wantErr: true},
		{name: "loopback", raw: "https://127.0.0.1/mcp", wantErr: true},
		{name: "localhost", raw: "https://localhost/mcp", wantErr: true},
		{name: "private ipv4", raw: "https://10.0.0.8/mcp", wantErr: true},
		{name: "link local", raw: "https://169.254.1.1/mcp", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidatePublicHTTPSURL(tt.raw)
			if tt.wantErr && err == nil {
				t.Fatalf("expected error for %q", tt.raw)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error for %q: %v", tt.raw, err)
			}
		})
	}
}
