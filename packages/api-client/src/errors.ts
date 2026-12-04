import type { Problem } from './types';

/** Codes the client adds to the ones of the API contract. */
export const CLIENT_ERROR_CODES = {
  /** The request did not reach the API (DNS, connection refused, offline, CORS). */
  network: 'network',
  /** The API answered with something that is not the contract (no JSON, no envelope). */
  invalidResponse: 'invalid_response',
  /** An HTTP error without a problem document and without a mapped status. */
  http: 'http_error',
} as const;

const STATUS_CODES: Record<number, string> = {
  400: 'validation',
  401: 'unauthenticated',
  403: 'forbidden',
  404: 'not_found',
  409: 'conflict',
  413: 'too_large',
  429: 'rate_limited',
  502: 'unavailable',
  503: 'unavailable',
  504: 'unavailable',
};

/** Every failed API call throws this. `problem` is the RFC 9457 document of the server, or one built by the client. */
export class ApiError extends Error {
  readonly problem: Problem;

  constructor(problem: Problem, options?: { cause?: unknown }) {
    super(problem.detail ? `${problem.title}: ${problem.detail}` : problem.title, options);
    this.name = 'ApiError';
    this.problem = problem;
  }

  get status(): number {
    return this.problem.status;
  }

  get code(): string {
    return this.problem.code;
  }

  get detail(): string | undefined {
    return this.problem.detail;
  }

  /** True when signing in (again) can fix it. */
  get isUnauthenticated(): boolean {
    return this.problem.code === 'unauthenticated';
  }

  get isMfaRequired(): boolean {
    return this.problem.code === 'mfa_required';
  }

  get isNotFound(): boolean {
    return this.problem.code === 'not_found';
  }

  get isUnavailable(): boolean {
    return this.problem.code === 'unavailable' || this.problem.code === CLIENT_ERROR_CODES.network;
  }

  /** Field errors of a validation problem, keyed by field. */
  get fieldErrors(): Record<string, string> {
    const out: Record<string, string> = {};
    for (const entry of this.problem.errors ?? []) out[entry.field] = entry.message;
    return out;
  }

  /** Codes of the field errors that carry one (e.g. "reserved_name"), keyed by field. */
  get fieldCodes(): Record<string, string> {
    const out: Record<string, string> = {};
    for (const entry of this.problem.errors ?? []) if (entry.code) out[entry.field] = entry.code;
    return out;
  }

  /** Plain object for passing an error from a server component to a client component. */
  toJSON(): Problem {
    return this.problem;
  }
}

export function isApiError(value: unknown): value is ApiError {
  return value instanceof ApiError;
}

/** Turns anything thrown into an ApiError. */
export function toApiError(value: unknown): ApiError {
  if (value instanceof ApiError) return value;
  return networkError(value);
}

export function networkError(cause: unknown): ApiError {
  return new ApiError(
    {
      type: 'about:blank',
      title: 'Network error',
      status: 0,
      code: CLIENT_ERROR_CODES.network,
      detail: cause instanceof Error ? cause.message : undefined,
    },
    { cause },
  );
}

export function invalidResponseError(status: number, detail: string): ApiError {
  return new ApiError({
    type: 'about:blank',
    title: 'Invalid response',
    status,
    code: CLIENT_ERROR_CODES.invalidResponse,
    detail,
  });
}

function isProblem(value: unknown): value is Problem {
  return (
    typeof value === 'object' &&
    value !== null &&
    typeof (value as Problem).title === 'string' &&
    typeof (value as Problem).code === 'string'
  );
}

/** Builds the error for a non-2xx response. `body` is the parsed JSON body, if there was one. */
export function errorFromResponse(
  status: number,
  statusText: string,
  body: unknown,
  retryAfterHeader: string | null,
): ApiError {
  const retryAfter = retryAfterHeader ? Number.parseInt(retryAfterHeader, 10) : Number.NaN;
  const problem: Problem = isProblem(body)
    ? { ...body, status: body.status || status }
    : {
        type: 'about:blank',
        title: statusText || `HTTP ${status}`,
        status,
        code: STATUS_CODES[status] ?? (status >= 500 ? 'unavailable' : CLIENT_ERROR_CODES.http),
      };
  if (problem.retry_after_sec === undefined && Number.isFinite(retryAfter)) {
    problem.retry_after_sec = retryAfter;
  }
  return new ApiError(problem);
}
