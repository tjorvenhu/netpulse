package namecheck

import "testing"

// Invisible characters, spelled out so that they stay visible in the source.
var (
	combiningDiaeresis = string(rune(0x0308))
	zeroWidthSpace     = string(rune(0x200b))
	softHyphen         = string(rune(0x00ad))
)

func TestFold(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Admin", "admin"},
		{"аdmin", "admin"}, // Cyrillic а
		{"АДМІН", "a mih"}, // Cyrillic Д has no Latin twin and separates, Н reads as H
		{"ＡＤＭＩＮ", "admin"},
		{"Ädmin", "admin"},
		{"A" + combiningDiaeresis + "dmin", "admin"}, // combining diaeresis
		{"ad" + zeroWidthSpace + "min", "admin"},     // zero-width space
		{"adm1n", "admin"},
		{"n3tpulse", "netpuise"},
		{"0fficial", "officiai"},
		{"$upp0rt", "support"},
		{"@dmin", "admin"},
		{"s u p p o r t", "s u p p o r t"},
		{"Straße", "strasse"},
		{"Łódź", "iodz"},
		{"Œuvre", "oeuvre"},
		{"Μοd", "mod"}, // Greek Μ and ο
		{"Team #2", "team 2"},
		{"", ""},
	} {
		if got := Fold(tc.in); got != tc.want {
			t.Errorf("Fold(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCheck(t *testing.T) {
	reserved := []string{"admin", "netpulse", "api", "me", "new", "settings", "partner-lab", "null"}
	for _, tc := range []struct {
		name string
		want string
	}{
		// brand, also behind look-alikes
		{"NetPulse Fan", CodeBrand},
		{"n3tpulse", CodeBrand},
		{"NΕΤΡULSΕ", CodeBrand}, // Greek capitals
		{"net-pulse", CodeBrand},
		{"Acme Probes", CodeBrand}, // configured brand
		{"ａｃｍｅ", CodeBrand},
		// roles
		{"admin", CodeImpersonation},
		{"аdmin", CodeImpersonation},
		{"ＡＤＭＩＮ", CodeImpersonation},
		{"Ädmin", CodeImpersonation},
		{"adm1n", CodeImpersonation},
		{"admln", CodeImpersonation},
		{"0fficial", CodeImpersonation},
		{"s u p p o r t", CodeImpersonation},
		{"S.U.P.P.O.R.T", CodeImpersonation},
		{"m o d", CodeImpersonation},
		{"Sys Op", CodeImpersonation},
		{"The Mod", CodeImpersonation},
		{"M0D", CodeImpersonation},
		{"n0c", CodeImpersonation},
		{"r00t", CodeImpersonation},
		{"7eam Berlin", CodeImpersonation},
		{"$taff", CodeImpersonation},
		{"Security Desk", CodeImpersonation},
		{"supportdesk", CodeImpersonation},
		{"mysupport", CodeImpersonation},
		{"Alice Admin", CodeImpersonation},
		{"admin" + zeroWidthSpace, CodeImpersonation},
		{"Мοd", CodeImpersonation}, // Cyrillic М, Greek ο
		// refused words
		{"Sh1t Happens", CodeNotAllowed},
		// reserved list
		{"API", CodeReserved},
		{"Me", CodeReserved},
		{"Settings", CodeReserved},
		{"Partner Lab", CodeReserved},
		{"Partner Lab Berlin", CodeReserved},
		{"Pαrtner-Lαb", CodeReserved},
		{"null", CodeReserved},
		// no false positives
		{"Modesty", ""},
		{"Nocturne", ""},
		{"Model Railway", ""},
		{"Teamster", ""},
		{"Rooted", ""},
		{"Me and my nodes", ""},
		{"New York Lab", ""},
		{"API Fan Club", ""},
		{"Alice", ""},
		{"Jürgen Müller", ""},
		{"Łukasz", ""},
		{"Олег", ""},
		{"Νίκος", ""},
		{"東京ノード", ""},
		{"Node 42", ""},
		{"Mo Dee", ""},
		{"", ""},
	} {
		p := Check(tc.name, Options{Subject: "display name", BrandName: "Acme", Reserved: reserved})
		if p.Code != tc.want {
			t.Errorf("Check(%q) = %q (%s), want %q", tc.name, p.Code, p.Message, tc.want)
		}
	}
}

func TestMessagesAndFieldCodes(t *testing.T) {
	for _, tc := range []struct {
		name, msg, field string
	}{
		{"netpulse-fan", "The handle must not contain the name of the platform.", FieldCodeReserved},
		{"admin-alice", "The handle must not suggest an official role.", FieldCodeReserved},
		{"partner-lab", "This handle is reserved.", FieldCodeReserved},
		{"kkk-fan", "This handle is not allowed.", FieldCodeNotAllowed},
		{"alice", "", ""},
	} {
		p := Check(tc.name, Options{Subject: "handle", Reserved: []string{"partner-lab"}})
		if p.Message != tc.msg || p.FieldCode() != tc.field || p.OK() != (tc.msg == "") {
			t.Errorf("Check(%q) = %+v, field code %q", tc.name, p, p.FieldCode())
		}
	}
}

// The check before folding refused these; folding must not let them through.
func TestNoLoosening(t *testing.T) {
	for _, name := range []string{"netÄpulse", "adminé", "Ωadmin", "supportж", "net" + softHyphen + "pulse"} {
		if Check(name, Options{Subject: "handle"}).OK() {
			t.Errorf("%q passes", name)
		}
	}
}
