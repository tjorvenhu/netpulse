import { ApiError } from '../errors';
import type { HttpMethod, Query } from '../transport';
import type { Meta, Page, Problem } from '../types';
import type { DemoOptions } from './contract';
import type { World } from './model';

// ---------------------------------------------------------------------------
// Problems
// ---------------------------------------------------------------------------

export function problem(
  status: number,
  code: string,
  title: string,
  detail?: string,
  errors?: Problem['errors'],
): ApiError {
  const body: Problem = { type: 'about:blank', title, status, code };
  if (detail !== undefined) body.detail = detail;
  if (errors !== undefined) body.errors = errors;
  return new ApiError(body);
}

export const notFound = (detail = 'The resource does not exist.'): ApiError =>
  problem(404, 'not_found', 'Not found', detail);

/** The path is not served by the demo. Told apart from a missing record by its detail. */
export const UNKNOWN_ROUTE_DETAIL = 'The demo does not serve this route.';
export const unknownRoute = (method: string, path: string): ApiError =>
  problem(404, 'not_found', 'Not found', `${UNKNOWN_ROUTE_DETAIL} ${method} ${path}`);

export const validation = (errors: NonNullable<Problem['errors']>, detail?: string): ApiError =>
  problem(400, 'validation', 'Validation failed', detail ?? errors[0]?.message, errors);

export const invalid = (field: string, message: string): ApiError => validation([{ field, message }]);

export const unauthenticated = (detail = 'Sign in to continue.'): ApiError =>
  problem(401, 'unauthenticated', 'Not signed in', detail);

export const mfaRequired = (): ApiError =>
  problem(401, 'mfa_required', 'Second factor required', 'Enter the code of your second factor.');

export const conflict = (detail: string): ApiError => problem(409, 'conflict', 'Conflict', detail);

export const passwordChangeRequired = (): ApiError =>
  problem(403, 'password_change_required', 'Password change required', 'Set a new password before using this account.');

/** The answer of the API to an account whose role needs a second factor it does not have yet. */
export const mfaSetupRequired = (): ApiError =>
  problem(
    401,
    'mfa_required',
    'Second factor required',
    'This role requires a second factor. Set it up before using the operations center.',
  );

// ---------------------------------------------------------------------------
// Query
// ---------------------------------------------------------------------------

/** Reads query parameters the way the API does: several values repeated or comma separated. */
export class QueryReader {
  private readonly query: Query;

  constructor(query: Query | undefined) {
    this.query = query ?? {};
  }

  text(key: string): string | null {
    const value = this.query[key];
    if (value === null || value === undefined) return null;
    const text = Array.isArray(value) ? value.join(',') : String(value);
    return text.trim() === '' ? null : text.trim();
  }

  list(key: string): string[] | null {
    const text = this.text(key);
    if (text === null) return null;
    const values = text
      .split(',')
      .map((entry) => entry.trim())
      .filter((entry) => entry !== '');
    return values.length > 0 ? values : null;
  }

  number(key: string): number | null {
    const text = this.text(key);
    if (text === null) return null;
    const value = Number(text);
    if (!Number.isFinite(value)) throw invalid(key, `"${text}" is not a number.`);
    return value;
  }

  bool(key: string): boolean | null {
    const text = this.text(key);
    if (text === null) return null;
    if (text === 'true' || text === '1') return true;
    if (text === 'false' || text === '0') return false;
    throw invalid(key, `"${text}" is not true or false.`);
  }

  time(key: string): number | null {
    const text = this.text(key);
    if (text === null) return null;
    const value = Date.parse(text);
    if (!Number.isFinite(value)) throw invalid(key, `"${text}" is not an RFC 3339 timestamp.`);
    return value;
  }
}

// ---------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------

export interface Ctx {
  world: World;
  /** The clock of this request in ms. */
  now: number;
  method: HttpMethod;
  path: string;
  params: Record<string, string>;
  query: QueryReader;
  body: unknown;
  options: DemoOptions;
  /** True when the demo web session is signed in. */
  signedIn: boolean;
}

export interface Reply<T = unknown> {
  data: T;
  page?: Page;
  meta?: Partial<Meta>;
}

export type Handler = (ctx: Ctx) => Reply;

/** One route of a demo module: method, path pattern with :params, handler. */
export type DemoRoute = [method: HttpMethod, pattern: string, handler: Handler];
export type TextHandler = (ctx: Ctx) => string;

export function param(ctx: Ctx, name: string): string {
  return ctx.params[name] ?? '';
}

/** The JSON body as an object. Anything else is a validation problem. */
export function bodyObject(ctx: Ctx): Record<string, unknown> {
  if (typeof ctx.body !== 'object' || ctx.body === null || Array.isArray(ctx.body)) {
    throw validation([{ field: 'body', message: 'A JSON object is required.' }]);
  }
  return ctx.body as Record<string, unknown>;
}

export function stringField(body: Record<string, unknown>, field: string): string {
  const value = body[field];
  return typeof value === 'string' ? value.trim() : '';
}
