// Package namecheck refuses names that could pass for the platform or for an
// official role: handles, community display names and the display name of a
// self-registered account. Look-alike letters are folded first, so that
// "аdmin" with a Cyrillic а, "ＡＤＭＩＮ", "Ädmin", "adm1n" and "s u p p o r t"
// are caught like "admin".
package namecheck

import (
	"strings"
	"unicode"
)

// Fold returns the skeleton of s: lower case, Latin diacritics removed,
// Cyrillic, Greek and fullwidth look-alikes mapped to Latin letters, leet
// digits and symbols mapped to letters (0 o, 1 i, 3 e, 4 a, 5 s, 7 t, @ a,
// $ s) and l folded onto i, because 1 stands for both. Every other character
// separates words; the words are joined by single spaces.
func Fold(s string) string { return fold(s, true) }

// fold maps s to lower-case Latin words. With leet, digits, @ and $ count as
// letters and l is folded onto i; without, digits stay and @ and $ separate.
func fold(s string, leet bool) string {
	var b strings.Builder
	space := false
	put := func(t string) {
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteString(t)
	}
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Cf, r) {
			// combining marks and invisible characters: a plus U+0308 is "a",
			// "ad" U+200B "min" is "admin"
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0 // fullwidth ASCII
		}
		t := letters(r)
		if leet {
			if l, ok := leetSymbols[r]; ok {
				t = l
			}
			t = strings.Map(leetLetter, t)
		}
		if t == "" {
			space = true
			continue
		}
		put(t)
	}
	return b.String()
}

// letters returns the Latin letters or the digit r stands for, or "" when r
// separates words.
func letters(r rune) string {
	if l, ok := lookalike[r]; ok {
		return string(l)
	}
	if r < 0x80 {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return string(r)
		case r >= 'A' && r <= 'Z':
			return string(r + 'a' - 'A')
		}
		return ""
	}
	if r == 'İ' {
		return "i" // lowers to the ASCII i
	}
	if t, ok := latin[unicode.ToLower(r)]; ok {
		return t
	}
	return ""
}

// leetSymbols are the symbols that stand for letters.
var leetSymbols = map[rune]string{'@': "a", '$': "s"}

// leetLetter maps a digit to the letter it stands for and folds l onto i.
func leetLetter(r rune) rune {
	switch r {
	case '0':
		return 'o'
	case '1', 'l':
		return 'i'
	case '3':
		return 'e'
	case '4':
		return 'a'
	case '5':
		return 's'
	case '7':
		return 't'
	}
	return r
}

// lookalike maps Cyrillic and Greek letters to the Latin letter they look
// like. Upper and lower case are listed apart where they look different
// (Greek Η is H, η is n).
var lookalike = map[rune]rune{
	// Cyrillic
	'А': 'a', 'а': 'a', 'В': 'b', 'в': 'b', 'Е': 'e', 'е': 'e', 'Ё': 'e', 'ё': 'e', 'К': 'k', 'к': 'k',
	'М': 'm', 'м': 'm', 'Н': 'h', 'н': 'h', 'О': 'o', 'о': 'o', 'Р': 'p', 'р': 'p', 'С': 'c', 'с': 'c',
	'Т': 't', 'т': 't', 'У': 'y', 'у': 'y', 'Х': 'x', 'х': 'x', 'Ѕ': 's', 'ѕ': 's', 'І': 'i', 'і': 'i',
	'Ї': 'i', 'ї': 'i', 'Ј': 'j', 'ј': 'j', 'Ԁ': 'd', 'ԁ': 'd', 'Ү': 'y', 'ү': 'y', 'Һ': 'h', 'һ': 'h',
	'Ӏ': 'l', 'ӏ': 'l', 'Ԛ': 'q', 'ԛ': 'q', 'Ԝ': 'w', 'ԝ': 'w', 'п': 'n', 'г': 'r', 'ь': 'b', 'З': '3',
	// Greek
	'Α': 'a', 'α': 'a', 'Β': 'b', 'β': 'b', 'Ε': 'e', 'ε': 'e', 'Ζ': 'z', 'Η': 'h', 'η': 'n', 'Ι': 'i',
	'ι': 'i', 'Κ': 'k', 'κ': 'k', 'Μ': 'm', 'μ': 'u', 'Ν': 'n', 'ν': 'v', 'Ο': 'o', 'ο': 'o', 'Ρ': 'p',
	'ρ': 'p', 'Τ': 't', 'τ': 't', 'Υ': 'y', 'υ': 'u', 'Χ': 'x', 'χ': 'x', 'ω': 'w', 'ς': 's', 'ϲ': 'c',
	'Ϲ': 'c', 'ί': 'i', 'ό': 'o', 'ά': 'a', 'έ': 'e', 'ύ': 'u', 'ϊ': 'i', 'ϋ': 'u',
	// Latin letters outside the two blocks below that read as ASCII
	'ɑ': 'a', 'ɡ': 'g', 'ɪ': 'i', 'ʀ': 'r', 'ᴀ': 'a', 'ᴅ': 'd', 'ᴇ': 'e', 'ᴍ': 'm', 'ɴ': 'n', 'ᴏ': 'o',
	'ꜱ': 's', 'ᴛ': 't', 'ᴜ': 'u',
}

// latin maps the lower-case letters of Latin-1 Supplement and Latin
// Extended-A to their base letters. Upper case is lowered before the lookup.
var latin = map[rune]string{
	// Latin-1 Supplement
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'æ': "ae", 'ç': "c",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ì': "i", 'í': "i", 'î': "i", 'ï': "i",
	'ð': "d", 'ñ': "n", 'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o",
	'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ý': "y", 'ÿ': "y", 'þ': "th", 'ß': "ss",
	// Latin Extended-A
	'ā': "a", 'ă': "a", 'ą': "a", 'ć': "c", 'ĉ': "c", 'ċ': "c", 'č': "c", 'ď': "d", 'đ': "d",
	'ē': "e", 'ĕ': "e", 'ė': "e", 'ę': "e", 'ě': "e", 'ĝ': "g", 'ğ': "g", 'ġ': "g", 'ģ': "g",
	'ĥ': "h", 'ħ': "h", 'ĩ': "i", 'ī': "i", 'ĭ': "i", 'į': "i", 'ı': "i", 'ĳ': "ij", 'ĵ': "j",
	'ķ': "k", 'ĸ': "k", 'ĺ': "l", 'ļ': "l", 'ľ': "l", 'ŀ': "l", 'ł': "l", 'ń': "n", 'ņ': "n",
	'ň': "n", 'ŉ': "n", 'ŋ': "n", 'ō': "o", 'ŏ': "o", 'ő': "o", 'œ': "oe", 'ŕ': "r", 'ŗ': "r",
	'ř': "r", 'ś': "s", 'ŝ': "s", 'ş': "s", 'š': "s", 'ţ': "t", 'ť': "t", 'ŧ': "t", 'ũ': "u",
	'ū': "u", 'ŭ': "u", 'ů': "u", 'ű': "u", 'ų': "u", 'ŵ': "w", 'ŷ': "y", 'ź': "z", 'ż': "z",
	'ž': "z", 'ſ': "s",
}
