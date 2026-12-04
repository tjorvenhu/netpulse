/**
 * Port of backend/internal/namecheck: refuses names that pass for the platform or an official
 * role, look-alike letters folded. Same codes, same English messages as the server.
 */

/** Field error codes of `Problem.errors[].code`. */
export const NAME_FIELD_CODES = {
  reserved: 'reserved_name',
  notAllowed: 'name_not_allowed',
} as const;

const BRAND = 'netpulse';

const IMPERSONATION_WORDS = [
  'admin',
  'administrator',
  'moderator',
  'mod',
  'official',
  'support',
  'staff',
  'team',
  'security',
  'sysop',
  'root',
  'system',
  'helpdesk',
  'abuse',
  'noc',
  'postmaster',
  'webmaster',
  'hostmaster',
  'netpulse',
];

const ABUSE_WORDS = [
  'nazi',
  'hitler',
  'fuck',
  'shit',
  'porn',
  'rape',
  'kkk',
  'nigg',
  'faggot',
  'cunt',
];

/** Cyrillic and Greek letters that look like Latin ones. Case matters (Greek Η is H, η is n). */
const LOOKALIKE: Record<string, string> = pairs(
  // Cyrillic
  'Аa аa Вb вb Еe еe Ёe ёe Кk кk Мm мm Нh нh Оo оo Рp рp Сc сc Тt тt Уy уy Хx хx Ѕs ѕs Іi іi ' +
    'Їi їi Јj јj Ԁd ԁd Үy үy Һh һh Ӏl ӏl Ԛq ԛq Ԝw ԝw пn гr ьb ' +
    // Greek
    'Αa αa Βb βb Εe εe Ζz Ηh ηn Ιi ιi Κk κk Μm μu Νn νv Οo οo Ρp ρp Τt τt Υy υu Χx χx ωw ςs ϲc ' +
    'Ϲc ίi όo άa έe ύu ϊi ϋu ' +
    // Latin letters outside the two Latin blocks that read as ASCII
    'ɑa ɡg ɪi ʀr ᴀa ᴅd ᴇe ᴍm ɴn ᴏo ꜱs ᴛt ᴜu',
);

/** "Xy Zw" to { X: 'y', Z: 'w' }: first character maps to the rest. */
function pairs(spec: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const pair of spec.split(' ')) {
    const [from = '', ...to] = [...pair];
    out[from] = to.join('');
  }
  return out;
}

/** Latin letters that do not lose their diacritic through NFD. */
const LATIN: Record<string, string> = pairs(
  'æae ðd øo þth ßss đd ħh ıi ĳij ĸk ŀl łl ŉn ŋn œoe ŧt ſs',
);

const LEET: Record<string, string> = {
  '0': 'o',
  '1': 'i',
  l: 'i',
  '3': 'e',
  '4': 'a',
  '5': 's',
  '7': 't',
};
const LEET_SYMBOLS: Record<string, string> = { '@': 'a', $: 's' };

const MARK = /\p{Mn}/u;
const FORMAT = /\p{Cf}/u;

function letters(ch: string): string {
  const lookalike = LOOKALIKE[ch];
  if (lookalike) return lookalike;
  if (/^[a-z0-9]$/.test(ch)) return ch;
  if (/^[A-Z]$/.test(ch)) return ch.toLowerCase();
  const code = ch.codePointAt(0) ?? 0;
  // Latin-1 Supplement and Latin Extended-A
  if (code < 0xc0 || code > 0x17f) return '';
  const lower = ch.toLowerCase();
  if (LATIN[lower]) return LATIN[lower];
  const base = lower.normalize('NFD').replace(/\p{Mn}/gu, '');
  return /^[a-z]$/.test(base) ? base : '';
}

/** The words of a name, folded: see Fold in backend/internal/namecheck. */
function foldWords(name: string, leet: boolean): string[] {
  const words: string[] = [];
  let current = '';
  for (let ch of name) {
    if (MARK.test(ch) || FORMAT.test(ch)) continue;
    const code = ch.codePointAt(0) ?? 0;
    if (code >= 0xff01 && code <= 0xff5e) ch = String.fromCodePoint(code - 0xfee0);
    let t = letters(ch);
    if (leet) {
      t = LEET_SYMBOLS[ch] ?? t;
      t = [...t].map((c) => LEET[c] ?? c).join('');
    }
    if (t === '') {
      if (current) words.push(current);
      current = '';
    } else {
      current += t;
    }
  }
  if (current) words.push(current);
  return words;
}

/** Fold: lower case, look-alikes and leet mapped, words joined by single spaces. */
export function foldName(name: string): string {
  return foldWords(name, true).join(' ');
}

interface Form {
  words: string[];
  flat: string;
  norm: (s: string) => string;
}

function asciiFlat(s: string): string {
  return s.toLowerCase().replace(/[^a-z0-9]/g, '');
}

function forms(name: string): Form[] {
  const legacy: Form = {
    words: name
      .toLowerCase()
      .split(/[^\p{L}\p{Nd}]+/u)
      .filter(Boolean),
    flat: asciiFlat(name),
    norm: asciiFlat,
  };
  return [
    legacy,
    ...[false, true].map((leet) => {
      const words = foldWords(name, leet);
      return { words, flat: words.join(''), norm: (s: string) => foldWords(s, leet).join('') };
    }),
  ];
}

function hasWord(form: Form, word: string): boolean {
  for (let i = 0; i < form.words.length; i += 1) {
    let cat = '';
    for (let j = i; j < form.words.length && cat.length < word.length; j += 1) {
      cat += form.words[j];
      if (cat === word) return true;
    }
  }
  return false;
}

export interface NameProblem {
  code: 'brand' | 'impersonation' | 'reserved' | 'not_allowed';
  fieldCode: (typeof NAME_FIELD_CODES)[keyof typeof NAME_FIELD_CODES];
  message: string;
}

/** Why `name` cannot be used, or null. `subject` names the field: "display name", "handle". */
export function nameProblem(
  name: string,
  subject: string,
  reserved: readonly string[] = [],
): NameProblem | null {
  const all = forms(name);
  const reservedName = (code: NameProblem['code'], message: string): NameProblem => ({
    code,
    fieldCode: NAME_FIELD_CODES.reserved,
    message,
  });
  for (const form of all) {
    const brand = form.norm(BRAND);
    if (brand.length >= 3 && form.flat.includes(brand)) {
      return reservedName('brand', `The ${subject} must not contain the name of the platform.`);
    }
  }
  for (const form of all) {
    if (ABUSE_WORDS.some((word) => form.flat.includes(form.norm(word)))) {
      return {
        code: 'not_allowed',
        fieldCode: NAME_FIELD_CODES.notAllowed,
        message: `This ${subject} is not allowed.`,
      };
    }
  }
  for (const form of all) {
    for (const word of IMPERSONATION_WORDS) {
      const w = form.norm(word);
      if (
        hasWord(form, w) ||
        (word.length >= 5 && (form.flat.startsWith(w) || form.flat.endsWith(w)))
      ) {
        return reservedName('impersonation', `The ${subject} must not suggest an official role.`);
      }
    }
  }
  for (const form of all) {
    if (form.flat === '') continue;
    for (const entry of reserved) {
      const w = form.norm(entry);
      if (w !== '' && (form.flat === w || (w.length >= 5 && hasWord(form, w)))) {
        return reservedName('reserved', `This ${subject} is reserved.`);
      }
    }
  }
  return null;
}
