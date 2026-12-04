/**
 * Local ESLint rules for NetPulse.
 *
 * css/no-raw-color: colors live in packages/ui/src/tokens.css only. Every other
 * stylesheet refers to them through var(--np-*).
 */

const COLOR_FUNCTIONS = /^(rgb|rgba|hsl|hsla|hwb|lab|lch|oklab|oklch|color)$/i;
const HEX_IN_TEXT = /#(?:[0-9a-f]{8}|[0-9a-f]{6}|[0-9a-f]{3,4})\b/i;

const noRawColor = {
  meta: {
    type: 'problem',
    docs: {
      description: 'Forbid raw color values outside of the design tokens',
    },
    schema: [],
    messages: {
      hex: 'Raw hex color "#{{value}}". Use a token from packages/ui/src/tokens.css.',
      fn: 'Raw color function "{{name}}()". Use a token from packages/ui/src/tokens.css.',
      custom: 'Raw hex color in a custom property. Use a token from packages/ui/src/tokens.css.',
    },
  },
  create(context) {
    return {
      Hash(node) {
        context.report({ loc: node.loc, messageId: 'hex', data: { value: node.value } });
      },
      Function(node) {
        if (COLOR_FUNCTIONS.test(node.name)) {
          context.report({ loc: node.loc, messageId: 'fn', data: { name: node.name } });
        }
      },
      Declaration(node) {
        // Custom property values are not parsed into nodes, so check the text.
        if (
          node.property.startsWith('--') &&
          node.value?.type === 'Raw' &&
          HEX_IN_TEXT.test(node.value.value)
        ) {
          context.report({ loc: node.loc, messageId: 'custom' });
        }
      },
    };
  },
};

export default {
  meta: { name: 'eslint-plugin-netpulse', version: '0.1.0' },
  rules: {
    'no-raw-color': noRawColor,
  },
};
