package agentapi

import (
	"bytes"
	"net/http"
	"strconv"

	"github.com/tjorvenhu/netpulse/protocol"
)

// signResponses signs every answer of next, success and error alike, with
// the controller keys (protocol/response.go, threat B2-7). The answer is
// buffered, so its exact bytes and status are known before it is signed.
// Answers of the agent API are small: the largest is a plan.
func (a *API) signResponses(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sw := &signingWriter{w: w}
		next(sw, r)
		if sw.status == 0 {
			sw.status = http.StatusOK
		}
		ts := a.clock.Now().UnixMilli()
		// The node ID and the nonce are echoed as the agent sent them,
		// before anything about them was checked: the answer to a refused
		// request is bound to that request as well.
		msg := protocol.ResponseSigningMessage(sw.status, r.Method, r.URL.RequestURI(),
			r.Header.Get(protocol.HeaderNode), r.Header.Get(protocol.HeaderNonce), ts, sw.buf.Bytes())
		h := w.Header()
		h.Set(protocol.HeaderResponseTimestamp, strconv.FormatInt(ts, 10))
		h.Set(protocol.HeaderResponseSignature, a.keys.SignResponse(msg))
		h.Set("Content-Length", strconv.Itoa(sw.buf.Len()))
		w.WriteHeader(sw.status)
		_, _ = w.Write(sw.buf.Bytes())
	}
}

// signingWriter holds an answer until it is signed.
type signingWriter struct {
	w      http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (s *signingWriter) Header() http.Header { return s.w.Header() }

func (s *signingWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
}

func (s *signingWriter) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.buf.Write(p)
}
