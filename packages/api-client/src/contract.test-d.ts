/**
 * Type tests: every client function against the operation it calls (contract-routes.ts), with the
 * server's shapes from types-openapi.ts (generated from the Go types of the handlers).
 *
 * Checked per function:
 *  - answer: every field the client type reads is sent by the server, with the same kind of
 *    value; a field the server may leave out or send as null is optional or nullable on the
 *    client as well. Literal unions on the client count as their base type, the server types
 *    every vocabulary as string or number.
 *  - query: every parameter the client sends is one the server reads.
 *  - body: every field the client sends is one the server reads, with the same kind of value.
 *
 * A failure names the function and the field, e.g.
 *   "public.overview.observed.median: the server may send null".
 * Vocabularies (the values of literal unions) are not compared: the Go types are plain strings.
 * Community routes are not in openapi.yaml and are not checked here (contract.test.ts checks
 * that they exist).
 */
import type { ApiClient } from './client';
import type { OPENAPI_ROUTES } from './contract-routes';
import type { Envelope } from './types';
import type { OperationBodies, OperationQueries, OperationResponses } from './types-openapi';

type IsAny<T> = 0 extends 1 & T ? true : false;
type IsLoose<T> = IsAny<T> extends true ? true : unknown extends T ? true : false;
type Primitive = string | number | boolean;
type Widen<T> = T extends string ? string : T extends number ? number : T extends boolean ? boolean : T;
type IsOptional<T, K extends keyof T> = Partial<Pick<T, K>> extends Pick<T, K> ? true : false;
type HasStringIndex<T> = string extends keyof T ? true : false;
type KnownKeys<T> = keyof {
  [K in keyof T as string extends K ? never : number extends K ? never : K]: T[K];
};
type Kind<T> = [T] extends [string] ? 'a string' : [T] extends [number] ? 'a number' : [T] extends [boolean] ? 'a boolean' : 'something else';

/** Problems of the client type H when the server sends W, as "path: problem" strings. */
export type Drift<H, W, P extends string = ''> =
  IsLoose<H> extends true
    ? never
    : IsLoose<W> extends true
      ? never
      :
          | (null extends W ? (null extends H ? never : `${P}: the server may send null`) : never)
          | Shape<Exclude<H, null | undefined>, Exclude<W, null | undefined>, P>;

type Shape<H, W, P extends string> = [W] extends [never]
  ? never
  : [W] extends [void]
    ? never
  : [H] extends [never] | [void]
    ? `${P}: the server sends a value`
    : [W] extends [readonly (infer WE)[]]
      ? [H] extends [readonly (infer HE)[]]
        ? Drift<HE, WE, `${P}[]`>
        : `${P}: the server sends an array`
      : [W] extends [Primitive]
        ? [W] extends [Widen<H>]
          ? never
          : `${P}: the server sends ${Kind<W>}`
        : [H] extends [object]
          ? ObjectDrift<H, W, P>
          : `${P}: the server sends an object`;

type ObjectDrift<H, W, P extends string> = H extends unknown
  ? HasStringIndex<W> extends true
    ? HasStringIndex<H> extends true
      ? Drift<H[string & keyof H], W[string & keyof W], `${P}{}`>
      : never
    : {
        [K in KnownKeys<H> & keyof H & string]: K extends keyof W
          ?
              | (IsOptional<W, K> extends true
                  ? IsOptional<H, K> extends true
                    ? never
                    : `${P}.${K}: the server may leave it out`
                  : never)
              | Drift<Exclude<H[K], undefined>, Exclude<W[K], undefined>, `${P}.${K}`>
          : `${P}.${K}: not sent by the server`;
      }[KnownKeys<H> & keyof H & string]
  : never;

/** Problems of a body B the client sends when the server reads W. */
export type BodyDrift<B, W, P extends string = ''> =
  IsLoose<B> extends true
    ? never
    : IsLoose<W> extends true
      ? never
      :
          | (null extends B ? (null extends W ? never : `${P}: the server does not take null`) : never)
          | BodyShape<Exclude<B, null | undefined>, Exclude<W, null | undefined>, P>;

type BodyShape<B, W, P extends string> = [B] extends [never]
  ? never
  : [W] extends [readonly (infer WE)[]]
    ? [B] extends [readonly (infer BE)[]]
      ? BodyDrift<BE, WE, `${P}[]`>
      : `${P}: the server reads an array`
    : [W] extends [Primitive]
      ? [Widen<B>] extends [W]
        ? never
        : `${P}: the server reads ${Kind<W>}`
      : [B] extends [object]
        ? HasStringIndex<W> extends true
          ? never
          : B extends unknown
            ? {
                [K in KnownKeys<B> & keyof B & string]: K extends keyof W
                  ? BodyDrift<Exclude<B[K], undefined>, Exclude<W[K], undefined>, `${P}.${K}`>
                  : `${P}.${K}: the server does not read it`;
              }[KnownKeys<B> & keyof B & string]
            : never
        : `${P}: the server reads an object`;

type At<T, Path extends string> = Path extends `${infer Head}.${infer Rest}`
  ? Head extends keyof T
    ? At<T[Head], Rest>
    : never
  : Path extends keyof T
    ? T[Path]
    : never;

type Client = Omit<ApiClient, 'transport'>;
type Routes = typeof OPENAPI_ROUTES;
type Name = keyof Routes;
type FnOf<N extends Name> = At<Client, N> extends (...args: infer A) => infer R ? { args: A; result: R } : never;

type DataOf<R> = R extends Promise<infer E> ? (E extends Envelope<infer T> ? T : E) : never;

/** The object arguments of a function that are not RequestOptions: its query or its body. */
type ObjectArgs<A> = A extends readonly unknown[]
  ? Exclude<{
      [I in keyof A]: Exclude<A[I], undefined> extends infer X
        ? X extends string | number | boolean | readonly unknown[]
          ? never
          : X extends object
            ? 'signal' extends keyof X
              ? never
              : X
            : never
        : never;
    }[number], undefined>
  : never;

type AnswerProblems = {
  [N in Name]: Drift<DataOf<FnOf<N>['result']>, OperationResponses[Routes[N]], N>;
}[Name];

type QueryProblems = {
  [N in Name]: Routes[N] extends `GET ${string}`
    ? [ObjectArgs<FnOf<N>['args']>] extends [never]
      ? never
      : Exclude<keyof ObjectArgs<FnOf<N>['args']> & string, OperationQueries[Routes[N]]> extends infer K extends string
      ? [K] extends [never]
        ? never
        : `${N}: the server does not read the query parameter ${K}`
      : never
    : never;
}[Name];

type BodyProblems = {
  [N in Name]: Routes[N] extends `GET ${string}`
    ? never
    : [ObjectArgs<FnOf<N>['args']>] extends [never]
      ? never
      : Routes[N] extends keyof OperationBodies
        ? BodyDrift<ObjectArgs<FnOf<N>['args']>, OperationBodies[Routes[N]], N>
        : `${N}: the server reads no body`;
}[Name];

/** 'none', or the problems: a failing assignment then names every one of them. */
type Report<Problems> = [Problems] extends [never] ? 'none' : Problems;

describe('the client against the server', () => {
  it('reads only what the server answers', () => {
    const problems: Report<AnswerProblems> = 'none';
    expectTypeOf(problems).toEqualTypeOf<'none'>();
  });
  it('sends only query parameters the server reads', () => {
    const problems: Report<QueryProblems> = 'none';
    expectTypeOf(problems).toEqualTypeOf<'none'>();
  });
  it('sends only body fields the server reads', () => {
    const problems: Report<BodyProblems> = 'none';
    expectTypeOf(problems).toEqualTypeOf<'none'>();
  });
});

describe('the drift check', () => {
  it('finds missing, optional and null fields', () => {
    type Server = { a: string; b?: number; c: string | null; list: { x: number }[]; map: Record<string, number> };
    expectTypeOf<Drift<{ a: 'x' | 'y'; b?: number; c: string | null; list: { x: number }[] }, Server>>().toEqualTypeOf<never>();
    expectTypeOf<Drift<{ a: string; z: number }, Server>>().toEqualTypeOf<'.z: not sent by the server'>();
    expectTypeOf<Drift<{ b: number }, Server>>().toEqualTypeOf<'.b: the server may leave it out'>();
    expectTypeOf<Drift<{ c: string }, Server>>().toEqualTypeOf<'.c: the server may send null'>();
    expectTypeOf<Drift<{ a: number }, Server>>().toEqualTypeOf<'.a: the server sends a string'>();
    expectTypeOf<Drift<{ list: { y: number }[] }, Server>>().toEqualTypeOf<'.list[].y: not sent by the server'>();
    expectTypeOf<Drift<{ map: Record<string, string> }, Server>>().toEqualTypeOf<'.map{}: the server sends a number'>();
  });
  it('finds body fields the server does not read', () => {
    type Server = { a: string; b?: number[] };
    expectTypeOf<BodyDrift<{ a: 'x'; b?: number[] }, Server>>().toEqualTypeOf<never>();
    expectTypeOf<BodyDrift<{ c: string }, Server>>().toEqualTypeOf<'.c: the server does not read it'>();
    expectTypeOf<BodyDrift<{ a: string | null }, Server>>().toEqualTypeOf<'.a: the server does not take null'>();
  });
});
