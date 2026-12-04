package auth

import (
	"encoding/json"
	"fmt"
	"net/mail"
	"net/netip"
	"net/url"
	"strings"

	"github.com/tjorvenhu/netpulse/backend/internal/httpx"
	"github.com/tjorvenhu/netpulse/backend/internal/httpx/contract"
	"github.com/tjorvenhu/netpulse/backend/internal/platform"
)

// ChannelKinds are the values of notification_channels.kind.
var ChannelKinds = []string{"email", "webhook", "discord", "slack", "matrix"}

// ChannelSealer seals notification_channels.config_enc. The notification
// engine reads and rewrites the same column (delivery, verification state),
// so both sides must use the sealer the server builds for the engine:
// platform.NewSealer over NETPULSE_SECRET_KEY.
type ChannelSealer interface {
	Seal(plaintext []byte) []byte
	Open(sealed []byte) ([]byte, error)
}

// NewChannelSealer returns the sealer of channel configs. previous are the
// keys of NETPULSE_SECRET_KEY_PREVIOUS: they open, they never seal.
func NewChannelSealer(secretKey []byte, previous ...[]byte) (ChannelSealer, error) {
	return platform.NewSealer(secretKey, previous...)
}

// storedChannelConfig is the stored form, the one notify.ChannelConfig reads:
// the email recipient is "to" there, "address" in the API.
type storedChannelConfig struct {
	To          string `json:"to,omitempty"`
	URL         string `json:"url,omitempty"`
	Secret      string `json:"secret,omitempty"`
	Homeserver  string `json:"homeserver,omitempty"`
	AccessToken string `json:"access_token,omitempty"`
	RoomID      string `json:"room_id,omitempty"`
}

// ChannelConfig is the decrypted configuration of a notification channel.
// Which fields are used depends on the kind:
//
//	email:   address
//	webhook: url, secret (16 to 256 characters, key of the HMAC signature)
//	discord: url (webhook URL)
//	slack:   url (webhook URL)
//	matrix:  homeserver (URL), room_id, access_token
type ChannelConfig struct {
	Address     string `json:"address,omitempty"`
	URL         string `json:"url,omitempty"`
	Secret      string `json:"secret,omitempty"`
	Homeserver  string `json:"homeserver,omitempty"`
	RoomID      string `json:"room_id,omitempty"`
	AccessToken string `json:"access_token,omitempty"`
}

func checkHTTPS(field, raw string) (string, *contract.ProblemField) {
	fail := func(msg string) (string, *contract.ProblemField) {
		f := httpx.Field(field, msg)
		return "", &f
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fail("Must be an https URL.")
	}
	if u.User != nil {
		return fail("Must not contain credentials.")
	}
	if len(raw) > 2000 {
		return fail("Must be at most 2000 characters.")
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".local") {
		return fail("Must be a public host.")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			return fail("Must be a public host.")
		}
	}
	return u.String(), nil
}

// ValidateChannelConfig checks and normalizes the config of a channel kind.
// Fields the kind does not use are dropped. Field names in the problem are
// prefixed with "config.".
//
// The URL check here refuses what is obviously not a public HTTPS endpoint.
// It does not replace the check of the resolved address at connection time,
// which belongs to the sender.
func ValidateChannelConfig(kind string, c ChannelConfig) (ChannelConfig, error) {
	var out ChannelConfig
	var fields []contract.ProblemField
	add := func(f *contract.ProblemField) {
		if f != nil {
			fields = append(fields, *f)
		}
	}
	switch kind {
	case "email":
		a, err := mail.ParseAddress(strings.TrimSpace(c.Address))
		if err != nil || len(c.Address) > 254 || strings.ContainsAny(c.Address, "\r\n") {
			fields = append(fields, httpx.Field("config.address", "Must be an email address."))
		} else {
			out.Address = strings.ToLower(a.Address)
		}
	case "webhook", "discord", "slack":
		u, f := checkHTTPS("config.url", c.URL)
		add(f)
		out.URL = u
		if kind == "webhook" {
			// The engine signs every request with it and refuses a
			// channel without one (notify.checkConfig).
			if len(c.Secret) < 16 || len(c.Secret) > 256 || strings.ContainsAny(c.Secret, "\r\n") {
				fields = append(fields, httpx.Field("config.secret", "Must have 16 to 256 characters on one line."))
			}
			out.Secret = c.Secret
		}
	case "matrix":
		u, f := checkHTTPS("config.homeserver", c.Homeserver)
		add(f)
		out.Homeserver = u
		out.RoomID = strings.TrimSpace(c.RoomID)
		if !strings.HasPrefix(out.RoomID, "!") || !strings.Contains(out.RoomID, ":") || len(out.RoomID) > 255 {
			fields = append(fields, httpx.Field("config.room_id", "Must be a room ID of the form !id:server."))
		}
		out.AccessToken = strings.TrimSpace(c.AccessToken)
		if out.AccessToken == "" || len(out.AccessToken) > 2000 || strings.ContainsAny(out.AccessToken, "\r\n ") {
			fields = append(fields, httpx.Field("config.access_token", "Is required."))
		}
	default:
		return out, httpx.Validation("Unknown channel kind.", httpx.Field("kind", "Must be one of "+strings.Join(ChannelKinds, ", ")+"."))
	}
	if len(fields) > 0 {
		return out, httpx.Validation("The channel configuration is not valid.", fields...)
	}
	return out, nil
}

// KeepChannelSecrets fills the secret fields a change left empty from the
// stored config: an API never shows a secret back, so a client that changes
// the URL of a webhook cannot send its secret again. The kind must be the
// stored one.
func KeepChannelSecrets(s ChannelSealer, enc []byte, in ChannelConfig) ChannelConfig {
	if s == nil || (in.Secret != "" && in.AccessToken != "") {
		return in
	}
	stored, err := OpenChannelConfig(s, enc)
	if err != nil {
		return in
	}
	if in.Secret == "" {
		in.Secret = stored.Secret
	}
	if in.AccessToken == "" {
		in.AccessToken = stored.AccessToken
	}
	return in
}

// SealChannelConfig encrypts a config for notification_channels.config_enc.
func SealChannelConfig(s ChannelSealer, c ChannelConfig) ([]byte, error) {
	b, err := json.Marshal(storedChannelConfig{To: c.Address, URL: c.URL, Secret: c.Secret,
		Homeserver: c.Homeserver, AccessToken: c.AccessToken, RoomID: c.RoomID})
	if err != nil {
		return nil, fmt.Errorf("auth: encode channel config: %w", err)
	}
	return s.Seal(b), nil
}

// OpenChannelConfig decrypts notification_channels.config_enc. Fields the
// engine keeps there for itself (the pending email verification) are not
// part of the result.
func OpenChannelConfig(s ChannelSealer, enc []byte) (ChannelConfig, error) {
	b, err := s.Open(enc)
	if err != nil {
		return ChannelConfig{}, fmt.Errorf("%w: %w", ErrDecrypt, err)
	}
	var st storedChannelConfig
	if err := json.Unmarshal(b, &st); err != nil {
		return ChannelConfig{}, fmt.Errorf("auth: decode channel config: %w", err)
	}
	return ChannelConfig{Address: st.To, URL: st.URL, Secret: st.Secret,
		Homeserver: st.Homeserver, AccessToken: st.AccessToken, RoomID: st.RoomID}, nil
}

// Summary is what an API response may show of a config: enough to recognize
// the channel, never a secret. A webhook URL is a secret as a whole (the path
// is the credential), so only its host is shown.
func (c ChannelConfig) Summary(kind string) string {
	switch kind {
	case "email":
		return c.Address
	case "matrix":
		if u, err := url.Parse(c.Homeserver); err == nil && u.Host != "" {
			return c.RoomID + " on " + u.Host
		}
		return c.RoomID
	default:
		if u, err := url.Parse(c.URL); err == nil {
			return u.Host
		}
		return ""
	}
}
