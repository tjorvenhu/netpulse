/** Details of an external source and its credentials (discovery page). */
export const sourceCredentials = {
  title: 'Credentials',
  intro:
    'A value saved here wins over the environment variable. The server stores it encrypted and never shows it again.',
  none: 'This source needs no credentials.',
  notConfigured: 'Not configured',
  column: 'Credentials',
  openFor: 'Credentials of {name}: {state}',
  origin: {
    stored: 'Set here',
    environment: 'From the environment',
    unset: 'Not set',
  },
  state: {
    stored: 'Set in the operations center. It wins over {env}.',
    environment: 'Comes from the environment variable {env}.',
    unset: 'Not set. The environment variable {env} is empty too.',
    endsWith: 'Ends with {hint}.',
    required: 'The source does not run without this value.',
    optional: 'Optional.',
    unreadable:
      'A saved value exists but cannot be decrypted with the current secret key. The source uses the environment variable until the value is saved again.',
    updated: 'Changed',
    updatedBy: 'by {name}',
  },
  applies: {
    next_run: 'Applies from the next sync. No restart needed.',
    next_poll: 'Applies from the next poll of the archive. No restart needed.',
  },
  invalid: {
    empty: 'Enter a value.',
    length: 'The value must be {min} to {max} characters long.',
    space: 'The value must not contain spaces, line breaks or control characters.',
  },
  secretLabel: 'New value',
  secretPlaceholder: 'Paste the key',
  listLabel: 'Collectors',
  save: 'Save',
  saveFor: 'Save {label}',
  saved: '{label} saved.',
  savedSync: '{label} saved. The sync of the source has started.',
  remove: 'Remove saved value',
  removeTitle: 'Remove the saved value?',
  removeToEnv: 'After that, the environment variable {env} applies again.',
  removeToNone: 'After that, no value is set: {env} is empty.',
  removeRequired: 'The source stops at its next run.',
  removed: 'Saved value of {label} removed.',
  readOnly: 'Only administrators can change credentials.',
  help: 'Where to get it',
  slots: {
    cloud_regions: {
      hetzner_api_token: {
        label: 'Hetzner Cloud API token',
        help: 'Cloud Console, project, Security, API tokens. Read only is enough.',
      },
    },
    cloudflare_radar: {
      api_token: {
        label: 'Cloudflare API token',
        help: 'Create a custom token with the permission Account, Radar, Read.',
      },
    },
    peeringdb: {
      api_key: {
        label: 'PeeringDB API key',
        help: 'Your PeeringDB profile, section API Keys. A key raises the request limit.',
      },
    },
    routeviews: {
      collectors: {
        label: 'RouteViews collectors',
        help: 'Directory names from the archive, separated by commas, for example route-views2. "off" switches the archive off.',
      },
    },
  },
};
