/**
 * Narrowing helpers for `noUncheckedIndexedAccess`: a missing element is a
 * broken fixture, so it fails loudly instead of flowing on as `undefined`.
 * Dependency-free leaf, like `iso-date-helpers`.
 */

export function defined<T>(value: T | undefined, what: string): T {
  if (value === undefined) {
    throw new Error(`Expected ${what} to be defined`);
  }
  return value;
}

/** Element at `index`; a negative index counts from the end. Throws when out of range. */
export function at<T>(items: readonly T[], index: number): T {
  return defined(items.at(index), `element ${index} of a ${items.length}-element list`);
}
