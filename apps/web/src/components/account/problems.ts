import type { ApiError } from '@netpulse/api-client';

/** Dictionary texts for the field error codes of the API (`Problem.errors[].code`). */
const CODED = { reserved_name: 'reservedName', name_not_allowed: 'nameNotAllowed' } as const;

type KnownRule = 'tooShort' | 'tooLong' | (typeof CODED)[keyof typeof CODED];

/**
 * The message of a field from a failed request. The API words its field messages in English
 * ("must have at least 10 characters"), so known rules get the text of the dictionary and
 * everything else shows the message of the API. A field error with a code wins over the
 * wording.
 */
export function fieldMessage(
  error: ApiError | undefined,
  field: string,
  known: Partial<Record<KnownRule, string>> = {},
): string | undefined {
  const message = error?.fieldErrors[field];
  if (!message) return undefined;
  const code = error?.fieldCodes[field];
  if (code && code in CODED) {
    const text = known[CODED[code as keyof typeof CODED]];
    if (text) return text;
  }
  if (known.tooShort && /at least/i.test(message)) return known.tooShort;
  if (known.tooLong && /at most/i.test(message)) return known.tooLong;
  return message;
}

/** True when the request failed with a problem that names one of the fields. */
export function hasFieldErrors(error: ApiError | undefined, fields: readonly string[]): boolean {
  if (!error) return false;
  return fields.some((field) => error.fieldErrors[field] !== undefined);
}
