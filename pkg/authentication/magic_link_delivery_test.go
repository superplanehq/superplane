package authentication_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/renderedtext/go-tackle"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/services"
	"github.com/superplanehq/superplane/pkg/workers"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestMagicLinkDeliveryAndRedemption(t *testing.T) {
	r := support.Setup(t)
	t.Cleanup(r.Close)
	account, err := models.CreateAccount("Magic Link User", "magic-link-delivery@example.com")
	require.NoError(t, err)
	signer := jwt.NewSigner("test-secret")
	handler := authentication.NewHandler(signer, r.AuthService, "test", "/templates", true, false, true)
	router := mux.NewRouter()
	handler.RegisterRoutes(router)
	issue := captureMagicCodeEmail(t, router, account.Email)
	verify := func(form url.Values) *httptest.ResponseRecorder {
		return postMagicCredential(router, "/auth/magic-code/verify", form)
	}
	assertSession := func(t *testing.T, response *httptest.ResponseRecorder, status int) {
		t.Helper()
		require.Equal(t, status, response.Code, response.Body.String())
		cookies := response.Result().Cookies()
		if status != http.StatusSeeOther {
			require.Empty(t, cookies)
			return
		}
		require.Len(t, cookies, 1)
		require.Equal(t, "account_token", cookies[0].Name)
		require.NoError(t, signer.Validate(cookies[0].Value, account.ID.String()))
	}

	t.Run("numeric lockout preserves the emailed link", func(t *testing.T) {
		numeric, link := issue(t)
		wrong := "000000"
		if strings.ReplaceAll(numeric.Get("code"), " ", "") == wrong {
			wrong = "111111"
		}
		for range 3 {
			assertSession(t, verify(url.Values{"email": {account.Email}, "code": {wrong}}), http.StatusUnauthorized)
		}
		assertSession(t, verify(numeric), http.StatusUnauthorized)
		assertSession(t, verify(link), http.StatusSeeOther)
		assertSession(t, verify(link), http.StatusUnauthorized)
	})

	t.Run("numeric redemption spends the link", func(t *testing.T) {
		numeric, link := issue(t)
		assertSession(t, verify(numeric), http.StatusSeeOther)
		assertSession(t, verify(link), http.StatusUnauthorized)
	})

	t.Run("link redemption spends the numeric code", func(t *testing.T) {
		numeric, link := issue(t)
		assertSession(t, verify(link), http.StatusSeeOther)
		assertSession(t, verify(numeric), http.StatusUnauthorized)
	})

	t.Run("concurrent redemption grants one session", func(t *testing.T) {
		numeric, link := issue(t)
		lookedUp := make(chan struct{}, 2)
		release := make(chan struct{})
		queries := database.DB(t.Context()).Callback().Query()
		const callback = "test:wait_for_both_magic_code_lookups"
		require.NoError(t, queries.After("gorm:query").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table == "account_magic_codes" && tx.Error == nil {
				lookedUp <- struct{}{}
				<-release
			}
		}))
		t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })

		results := make(chan *httptest.ResponseRecorder, 2)
		for _, form := range []url.Values{numeric, link} {
			go func() { results <- verify(form) }()
		}
		bothLookedUp := func() bool {
			deadline := time.NewTimer(3 * time.Second)
			defer deadline.Stop()
			for range 2 {
				select {
				case <-lookedUp:
				case <-deadline.C:
					return false
				}
			}
			return true
		}()
		close(release)
		first, second := <-results, <-results
		require.True(t, bothLookedUp, "both requests must find the row before either can consume it")
		if first.Code != http.StatusSeeOther {
			first, second = second, first
		}
		assertSession(t, first, http.StatusSeeOther)
		assertSession(t, second, http.StatusUnauthorized)
	})
}

func captureMagicCodeEmail(t *testing.T, router http.Handler, email string) func(*testing.T) (url.Values, url.Values) {
	t.Helper()
	brokerURL, err := config.RabbitMQURL()
	require.NoError(t, err)
	connection, err := amqp.Dial(brokerURL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = connection.Close() })
	channel, err := connection.Channel()
	require.NoError(t, err)
	require.NoError(t, channel.ExchangeDeclare(messages.CanvasExchange, "direct", true, false, false, false, nil))
	queue, err := channel.QueueDeclare("", false, true, true, false, nil)
	require.NoError(t, err)
	require.NoError(t, channel.QueueBind(queue.Name, messages.MagicCodeRequestedRoutingKey, messages.CanvasExchange, false, nil))

	return func(t *testing.T) (url.Values, url.Values) {
		t.Helper()
		response := postMagicCredential(router, "/auth/magic-code/request", url.Values{"email": {email}})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		delivery, received, err := channel.Get(queue.Name, true)
		require.NoError(t, err)
		require.True(t, received, "no email request was published")

		mail := services.NewNoopEmailService()
		consumer := workers.NewMagicCodeEmailConsumer(brokerURL, mail, "https://app.example.com")
		require.NoError(t, consumer.Consume(tackle.NewFakeDelivery(delivery.Body)))
		emails := mail.SentMagicCodeEmails()
		require.Len(t, emails, 1)
		require.Equal(t, email, emails[0].ToEmail)
		link, err := url.Parse(emails[0].MagicLink)
		require.NoError(t, err)
		require.NotEmpty(t, link.Query().Get("token"))
		return url.Values{"email": {email}, "code": {emails[0].Code}}, link.Query()
	}
}

func postMagicCredential(router http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}
