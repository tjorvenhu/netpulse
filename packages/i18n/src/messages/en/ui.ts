/** Strings of the display components in @netpulse/ui. */
export const ui = {
  noData: 'no data',
  notAvailable: 'not available',
  demo: {
    tag: 'demo',
    tagHint: 'Synthetic demo data. Not a measurement.',
    bannerTitle: 'Demo mode',
    bannerText:
      'Every number on this page is synthetic. Nothing shown here was measured on the Internet.',
  },
  coverage: {
    nodes: '{count, plural, one {# node} other {# nodes}}',
    networks: '{count, plural, one {# network} other {# networks}}',
    countries: '{count, plural, one {# country} other {# countries}}',
    label: 'Based on',
  },
  freshness: {
    age: 'Data age {age}',
    newest: 'Newest measurement: {time}',
    none: 'No measurement received',
  },
  stat: {
    change24h: '24 h',
    changeLabel: 'Change over 24 hours: {value}',
  },
  time: {
    now: 'now',
  },
  copy: {
    label: 'Copy to clipboard',
    done: 'Copied',
    failed: 'Copy failed',
  },
  empty: {
    title: 'Nothing to show',
    filtered: 'No entry matches the filters.',
    clearFilters: 'Clear filters',
  },
  error: {
    title: 'This did not load',
    generic: 'The request failed.',
    network: 'The API did not answer. Check the connection and try again.',
    unavailable: 'This part of the platform is not available right now.',
    not_found: 'This entry does not exist.',
    forbidden: 'Your account does not have access to this.',
    unauthenticated: 'Your session has ended. Sign in again.',
    mfa_required: 'This needs a second factor.',
    rate_limited: 'Too many requests. Wait a moment and try again.',
    validation: 'The request was not valid.',
    conflict: 'The entry was changed in the meantime. Reload and try again.',
    code: 'Code {code}, status {status}',
  },
  loading: {
    label: 'Loading',
  },
  logo: {
    home: '{brand}, home',
  },
  nav: {
    main: 'Main navigation',
    menu: 'Menu',
    openMenu: 'Open menu',
    closeMenu: 'Close menu',
    collapseSidebar: 'Collapse sidebar',
    expandSidebar: 'Expand sidebar',
    skipToContent: 'Skip to content',
  },
  locale: {
    label: 'Language',
  },
  asn: {
    label: 'Autonomous system {asn}',
  },
  code: {
    label: 'Code',
  },
  distinction: {
    grade: 'Grade {grade}',
    limited: 'Limited distinction. It can no longer be earned.',
    awarded: 'Awarded {date}',
    locked: 'Not earned yet',
    empty: 'No distinctions yet',
    more: '{count} more',
  },
  signIn: {
    email: 'Email',
    password: 'Password',
    submit: 'Sign in',
    failed: 'Email or password is not correct.',
    code: 'Code from your authenticator app',
    codeHint: 'Six digits.',
    verify: 'Verify',
    codeFailed: 'The code is not correct.',
    back: 'Use another account',
    passkey: 'Sign in with a passkey',
    usePasskey: 'Use a passkey',
    or: 'or',
    passkeyOnly: 'This account confirms the sign-in with a passkey.',
  },
  score: {
    total: 'Contribution score',
    of: 'of {max}',
    points: '{points} of {max} points',
    notEligible: 'Not ranked yet',
    summary: 'Score components',
  },
};
