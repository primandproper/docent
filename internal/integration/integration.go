// Package integration is what every integration shares: a client that reads
// from a host the reader configured, and nothing else. It refuses redirects,
// bounds what it reads, gives up after a few seconds, and turns every way of
// not getting an answer into a reason a card can show.
//
// A tour never chooses where a request goes. The host and the token come from
// the reader; this package checks the host, and each integration checks the
// identifiers a tour supplied before they go into a URL.
package integration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/primandproper/primitives-go/v2/httpclient"
	"github.com/primandproper/primitives-go/v2/observability/logging"
	"github.com/primandproper/primitives-go/v2/observability/tracing"
)

const (
	// Remember is how long an answer is reused before the service is asked again.
	Remember = time.Minute
	// MaxRemembered bounds how many answers one integration holds at once. The
	// identifiers come from tours, so without it a tour could grow the memory.
	MaxRemembered = 256

	// patience is how long one request may take.
	patience = 5 * time.Second
	// maxAnswer bounds what is read of one response.
	maxAnswer = 8 << 20
)

type (
	// Client asks one service. Service is its name as a reader knows it
	// ("LaunchDarkly"), used in the reasons it gives.
	Client struct {
		_       struct{}
		doer    httpclient.Doer
		service string
	}

	// Problem is why a request has no answer.
	Problem struct {
		_ struct{}
		// Reason says why, in words a card can show. It is empty for NotFound.
		Reason string
		// NotFound is the service saying the thing isn't there: an answer of
		// its own kind, and worth remembering, unlike a failure to find out.
		NotFound bool
	}

	// bounded is a client that reads no more than maxAnswer of any response.
	bounded struct {
		_    struct{}
		doer httpclient.Doer
	}

	// limitedBody is a response body cut off at a limit, closing the whole one.
	limitedBody struct {
		io.Reader
		io.Closer
	}
)

// NewClient returns a client for one service. transport overrides how
// requests are sent; tests set it.
func NewClient(service string, transport http.RoundTripper, logger logging.Logger, tracerProvider tracing.Provider) (*Client, error) {
	client, err := httpclient.NewHTTPClient(
		httpclient.WithTimeout(patience),
		httpclient.WithTransport(transport),
		httpclient.WithLogger(logger),
		httpclient.WithTracerProvider(tracerProvider),
		// A redirect could carry the token to a host the reader never chose.
		httpclient.WithFollowRedirects(false),
	)
	if err != nil {
		return nil, fmt.Errorf("building the %s client: %w", service, err)
	}

	return &Client{doer: bounded{doer: client}, service: service}, nil
}

// Do sends a request and bounds how much of the answer can be read.
func (b bounded) Do(req *http.Request) (*http.Response, error) {
	res, err := b.doer.Do(req)
	if err != nil {
		return nil, err
	}

	res.Body = limitedBody{Reader: io.LimitReader(res.Body, maxAnswer), Closer: res.Body}

	return res, nil
}

// Get makes one request, sending authorization as the Authorization header,
// and decodes the JSON answer. A nil problem means there is an answer.
func Get[T any](ctx context.Context, c *Client, endpoint, authorization string) (*T, *Problem) {
	out, err := httpclient.Exchange[T](ctx, c.doer, http.MethodGet, endpoint, nil,
		httpclient.WithHeader("Authorization", authorization),
		httpclient.WithHeader("User-Agent", "docent"),
		// Nothing of a refusal's body is used, so none of it is read.
		httpclient.WithErrorBodyLimit(0),
	)
	if err == nil {
		return &out, nil
	}

	var (
		refused *httpclient.StatusError
		unsent  *url.Error
	)

	switch {
	case errors.As(err, &refused):
		return nil, c.refusal(refused.StatusCode)
	case errors.As(err, &unsent) && unsent.Timeout():
		return nil, &Problem{Reason: c.service + " didn't answer in time"}
	case errors.As(err, &unsent):
		return nil, &Problem{Reason: c.service + " can't be reached"}
	default:
		return nil, &Problem{Reason: c.service + "'s answer couldn't be read"}
	}
}

// refusal says why a response outside 2xx is no answer.
func (c *Client) refusal(status int) *Problem {
	switch {
	case status == http.StatusNotFound:
		return &Problem{NotFound: true}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &Problem{Reason: c.service + " refused the token"}
	case status == http.StatusTooManyRequests:
		return &Problem{Reason: c.service + " is rate limiting; try again shortly"}
	case status >= 300 && status < 400:
		return &Problem{Reason: "the configured " + c.service + " host redirects elsewhere"}
	default:
		return &Problem{Reason: fmt.Sprintf("%s answered %d", c.service, status)}
	}
}

// Origin checks a configured host and returns it as an origin to build URLs
// on: https, a host, and nothing else. An empty host is fallback, which may
// itself be empty for a service with no host of its own. problem says what
// is wrong.
func Origin(service, host, fallback string) (origin, problem string) {
	if host == "" {
		if fallback == "" {
			return "", "no `host` is configured for " + service
		}

		return fallback, ""
	}

	parsed, err := url.Parse(strings.TrimRight(host, "/"))

	switch {
	case err != nil || parsed.Host == "":
		return "", "the configured " + service + " host isn't a URL"
	case parsed.Scheme != "https":
		return "", "the configured " + service + " host must be https"
	case parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "":
		return "", "the configured " + service + " host must be an origin only: https://host"
	}

	return "https://" + parsed.Host, ""
}

// ValidToken reports whether a token is made only of characters that can go
// in a header: printable ASCII with no spaces.
func ValidToken(token string) bool {
	return token != "" && !strings.ContainsFunc(token, func(r rune) bool { return r < 0x21 || r > 0x7e })
}
