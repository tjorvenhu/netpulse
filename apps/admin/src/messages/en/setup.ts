/** First sign-in of an account: new password and second factor before the console opens. */
export const setup = {
  title: 'Set up your account',
  text: 'Your account needs these steps before you can use the operations center of {brand}.',
  signedInAs: 'Signed in as {email}.',
  stepsLabel: 'Steps of the setup',
  step: 'Step {number}',
  state: {
    done: 'Done',
    current: 'Now',
    waiting: 'After step {number}',
  },
  password: {
    title: 'Set a new password',
    text: 'Replace the one-time password with a password only you know.',
    done: 'New password set.',
  },
  factor: {
    title: 'Set up a second factor',
    text: 'Your role requires a second factor. Every sign-in asks for it.',
    waiting: 'Set a new password first.',
    method: 'Kind of second factor',
    app: 'Authenticator app',
    passkey: 'Passkey',
    appIntro: 'An app on your phone or computer shows a new six digit code every 30 seconds.',
    passkeyText:
      'Your browser, phone or security key keeps the passkey. You confirm it with the new password.',
    passkeyStart: 'Create passkey',
    passkeyUnsupported: 'This browser cannot create passkeys. Use an authenticator app.',
    passkeyNoSite: 'This server has no site set up for passkeys. Use an authenticator app.',
  },
  codes: {
    title: 'Store your recovery codes',
    text: 'A recovery code replaces the second factor for one sign-in, for example when the phone is lost. Download or copy the codes now and keep them where you keep passwords.',
    done: 'I stored the codes, continue',
  },
  logout: 'Sign out',
};
