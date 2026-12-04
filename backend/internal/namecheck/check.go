package namecheck

import (
	"fmt"
	"strings"
	"unicode"
)

// Problem codes. They are stable: clients and tests rely on them.
const (
	CodeBrand         = "brand"         // contains the name of the platform
	CodeImpersonation = "impersonation" // suggests an official role
	CodeReserved      = "reserved"      // matches an entry of the reserved list
	CodeNotAllowed    = "not_allowed"   // contains a refused word
)

// Field error codes sent to clients in ProblemField.code.
const (
	FieldCodeReserved   = "reserved_name"
	FieldCodeNotAllowed = "name_not_allowed"
)

// Brand is the name of the platform. It is refused anywhere in a name.
const Brand = "netpulse"

// ImpersonationWords suggest an official role. A name may not contain them
// as a word, and may not start or end with those of at least five letters.
var ImpersonationWords = []string{
	"admin", "administrator", "moderator", "mod", "official", "support", "staff", "team", "security",
	"sysop", "root", "system", "helpdesk", "abuse", "noc", "postmaster", "webmaster", "hostmaster", "netpulse",
}

// abuseWords are refused anywhere in a name.
var abuseWords = []string{"nazi", "hitler", "fuck", "shit", "porn", "rape", "kkk", "nigg", "faggot", "cunt"}

// Options describe one check.
type Options struct {
	// Subject names the field in the message: "handle", "display name".
	Subject string
	// BrandName is the configured name of the installation. It counts like
	// "netpulse" when it has at least three letters.
	BrandName string
	// Reserved are extra names, the rows of the table reserved_handles. A
	// name equal to an entry is refused; an entry of at least five letters is
	// also refused as a word or a sequence of words inside the name.
	Reserved []string
}

// Problem is why a name cannot be used. The zero value means none.
type Problem struct {
	Code    string
	Message string // English, ends with a full stop
}

// OK reports whether the name passed.
func (p Problem) OK() bool { return p.Code == "" }

// FieldCode is the code of the field error for clients: reserved_name or
// name_not_allowed, "" when the name passed.
func (p Problem) FieldCode() string {
	switch p.Code {
	case "":
		return ""
	case CodeNotAllowed:
		return FieldCodeNotAllowed
	}
	return FieldCodeReserved
}

// form is one reading of a name: its words and the words run together.
type form struct {
	words []string
	flat  string
	norm  func(string) string
}

// hasWord reports whether w is a word of the name, or several neighbouring
// words run together ("s u p p o r t", "sys op").
func (f form) hasWord(w string) bool {
	for i := range f.words {
		cat := ""
		for j := i; j < len(f.words) && len(cat) < len(w); j++ {
			cat += f.words[j]
			if cat == w {
				return true
			}
		}
	}
	return false
}

// forms returns the readings that are checked. The first is the reading of
// the check before folding existed (words of any letters, the flat form keeps
// only a to z and 0 to 9), so that folding never lets a name through that was
// refused before. The second folds look-alike letters, the third also reads
// digits and symbols as letters.
func forms(name string) []form {
	legacy := form{
		words: strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }),
		flat:  asciiFlat(name),
		norm:  asciiFlat,
	}
	out := []form{legacy}
	for _, leet := range []bool{false, true} {
		words := strings.Fields(fold(name, leet))
		out = append(out, form{words: words, flat: strings.Join(words, ""), norm: func(s string) string {
			return strings.ReplaceAll(fold(s, leet), " ", "")
		}})
	}
	return out
}

func asciiFlat(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Check returns why name cannot be used, or the zero Problem.
func Check(name string, o Options) Problem {
	subject := o.Subject
	if subject == "" {
		subject = "name"
	}
	brands := []string{Brand}
	if o.BrandName != "" {
		brands = append(brands, o.BrandName)
	}
	all := forms(name)
	for _, f := range all {
		for _, b := range brands {
			if nb := f.norm(b); len(nb) >= 3 && strings.Contains(f.flat, nb) {
				return Problem{CodeBrand, fmt.Sprintf("The %s must not contain the name of the platform.", subject)}
			}
		}
	}
	for _, f := range all {
		for _, w := range abuseWords {
			if nw := f.norm(w); nw != "" && strings.Contains(f.flat, nw) {
				return Problem{CodeNotAllowed, fmt.Sprintf("This %s is not allowed.", subject)}
			}
		}
	}
	for _, f := range all {
		for _, w := range ImpersonationWords {
			nw := f.norm(w)
			if f.hasWord(nw) || (len(w) >= 5 && (strings.HasPrefix(f.flat, nw) || strings.HasSuffix(f.flat, nw))) {
				return Problem{CodeImpersonation, fmt.Sprintf("The %s must not suggest an official role.", subject)}
			}
		}
	}
	for _, f := range all {
		if f.flat == "" {
			continue
		}
		for _, w := range o.Reserved {
			nw := f.norm(w)
			if nw != "" && (f.flat == nw || (len(nw) >= 5 && f.hasWord(nw))) {
				return Problem{CodeReserved, fmt.Sprintf("This %s is reserved.", subject)}
			}
		}
	}
	return Problem{}
}
