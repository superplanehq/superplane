package egress

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestPublicDNSRequiresBothAddressFamilies(t *testing.T) {
	for _, tc := range []struct {
		name        string
		unavailable bool
	}{{"complete result", false}, {"partial resolver failure", true}} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/dns-query", r.URL.Path)
				body, err := io.ReadAll(r.Body)
				var message dnsmessage.Message
				if err != nil || message.Unpack(body) != nil || len(message.Questions) != 1 {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				question := message.Questions[0]
				assert.Equal(t, "example.org.", question.Name.String())
				message.Response = true
				header := dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET}
				switch question.Type {
				case dnsmessage.TypeA:
					message.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AResource{A: [4]byte{93, 184, 216, 2}}}}
				case dnsmessage.TypeAAAA:
					if tc.unavailable {
						message.RCode = dnsmessage.RCodeServerFailure
						break
					}
					message.Answers = []dnsmessage.Resource{{Header: header, Body: &dnsmessage.AAAAResource{AAAA: netip.MustParseAddr("2606:4700:1000::5").As16()}}}
				}
				body, err = message.Pack()
				if !assert.NoError(t, err) {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/dns-message")
				_, _ = w.Write(body)
			}))
			defer server.Close()
			resolver := publicDNS{url: server.URL + "/dns-query", client: server.Client()}
			addresses, err := resolver.lookupNetIP(t.Context(), "example.org.")
			if tc.unavailable {
				require.Error(t, err)
				require.Empty(t, addresses)
				return
			}
			require.NoError(t, err)
			require.ElementsMatch(t, []netip.Addr{netip.MustParseAddr("93.184.216.2"), netip.MustParseAddr("2606:4700:1000::5")}, addresses)
		})
	}
}
