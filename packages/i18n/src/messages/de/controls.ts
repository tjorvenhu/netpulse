import type { Shape } from '../../translator';
import type { controls as en } from '../en/controls';

export const controls: Shape<typeof en> = {
  select: {
    placeholder: 'Auswählen',
  },
  combobox: {
    placeholder: 'Suchen',
    empty: 'Kein Treffer',
    loading: 'Suche läuft',
  },
  dialog: {
    close: 'Dialog schließen',
  },
  drawer: {
    close: 'Bereich schließen',
  },
  toast: {
    region: 'Benachrichtigungen',
    dismiss: 'Ausblenden',
  },
  banner: {
    dismiss: 'Ausblenden',
  },
  commandPalette: {
    title: 'Suche',
    placeholder: 'Suchen oder springen zu',
    empty: 'Kein Ergebnis',
    loading: 'Suche läuft',
    hintNavigate: 'navigieren',
    hintOpen: 'öffnen',
    hintClose: 'schließen',
  },
  input: {
    clear: 'Leeren',
    showPassword: 'Passwort anzeigen',
    hidePassword: 'Passwort verbergen',
  },
};
