/** Options of install.sh (backend/internal/installer/install.sh.tmpl). */
export const PROFILES = ['minimal', 'balanced', 'high_performance', 'anchor', 'custom'] as const;
export const CHANNELS = ['stable', 'beta', 'canary'] as const;

export type InstallProfile = (typeof PROFILES)[number];
export type InstallChannel = (typeof CHANNELS)[number];

export interface InstallOptions {
  profile: InstallProfile;
  channel: InstallChannel;
  token: string;
  paused: boolean;
}

export const DEFAULT_OPTIONS: InstallOptions = {
  profile: 'balanced',
  channel: 'stable',
  token: '',
  paused: false,
};

export const SCRIPT_FILE = 'netpulse-install.sh';

/** The script refuses any other character in a token, so the token never needs shell quoting. */
const TOKEN = /^[A-Za-z0-9_.-]{1,512}$/;

export function isValidToken(token: string): boolean {
  return token === '' || TOKEN.test(token);
}

/** The options as arguments. Defaults are left out, an invalid token as well. */
export function installArguments(options: InstallOptions): string[] {
  const args: string[] = [];
  const token = options.token.trim();
  if (token !== '' && TOKEN.test(token)) args.push('--token', token);
  if (options.profile !== DEFAULT_OPTIONS.profile) args.push('--profile', options.profile);
  if (options.channel !== DEFAULT_OPTIONS.channel) args.push('--channel', options.channel);
  if (options.paused) args.push('--paused');
  return args;
}

/** Single quotes for the URL. It comes from the configuration of the installation. */
export function shellQuote(value: string): string {
  return /^[A-Za-z0-9_./:@%+=-]+$/.test(value) ? value : `'${value.replace(/'/g, `'\\''`)}'`;
}

function joined(parts: string[]): string {
  return parts.filter((part) => part !== '').join(' ');
}

/** Download, read, then run: the way the script itself recommends. */
export function readFirstCommand(scriptUrl: string, options: InstallOptions): string {
  return [
    `curl -fsSL ${shellQuote(scriptUrl)} -o ${SCRIPT_FILE}`,
    `less ${SCRIPT_FILE}`,
    joined(['sudo sh', SCRIPT_FILE, ...installArguments(options)]),
  ].join('\n');
}

export function oneLineCommand(scriptUrl: string, options: InstallOptions): string {
  const args = installArguments(options);
  return joined([
    `curl -fsSL ${shellQuote(scriptUrl)} | sudo sh`,
    args.length > 0 ? `-s -- ${args.join(' ')}` : '',
  ]);
}

export function dryRunCommand(options: InstallOptions): string {
  return joined(['sudo sh', SCRIPT_FILE, '--dry-run', ...installArguments(options)]);
}

export const POWERSHELL_FILE = 'netpulse-install.ps1';

/** The options as parameters of install.ps1 (backend/internal/installer/install.ps1.tmpl). */
export function powershellArguments(options: InstallOptions): string[] {
  const args: string[] = [];
  const token = options.token.trim();
  if (token !== '' && TOKEN.test(token)) args.push('-Token', token);
  if (options.profile !== DEFAULT_OPTIONS.profile) args.push('-Profile', options.profile);
  if (options.channel !== DEFAULT_OPTIONS.channel) args.push('-Channel', options.channel);
  if (options.paused) args.push('-Paused');
  return args;
}

/** Single quotes in PowerShell: a quote inside is doubled. */
export function powershellQuote(value: string): string {
  return `'${value.replace(/'/g, "''")}'`;
}

/** Download, read, then run in a PowerShell window opened as administrator. */
export function windowsCommand(scriptUrl: string, options: InstallOptions): string {
  return [
    `Invoke-WebRequest -UseBasicParsing ${powershellQuote(scriptUrl)} -OutFile ${POWERSHELL_FILE}`,
    `notepad ${POWERSHELL_FILE}`,
    joined([
      'powershell -NoProfile -ExecutionPolicy Bypass -File',
      `.\\${POWERSHELL_FILE}`,
      ...powershellArguments(options),
    ]),
  ].join('\n');
}
