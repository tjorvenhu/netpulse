import type { ApiError } from '@netpulse/api-client';

/**
 * The message of a field from a failed request. The API words its field messages in English
 * ("must have at least 10 characters"), so known rules get the text of the dictionary and
 * everything else shows the message of the API.
 */
export function fieldMessage(
  error: ApiError | undefined,
  field: string,
  known: Partial<Record<'tooShort' | 'tooLong', string>> = {},
): string | undefined {
  const message = error?.fieldErrors[field];
  if (!message) return undefined;
  if (known.tooShort && /at least/i.test(message)) return known.tooShort;
  if (known.tooLong && /at most/i.test(message)) return known.tooLong;
  return message;
}

/** True when the request failed with a problem that names one of the fields. */
export function hasFieldErrors(error: ApiError | undefined, fields: readonly string[]): boolean {
  if (!error) return false;
  return fields.some((field) => error.fieldErrors[field] !== undefined);
}
