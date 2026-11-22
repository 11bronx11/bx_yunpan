export const revision = value => typeof value === 'string' && /^[1-9][0-9]*$/.test(value)
  && (value.length < 19 || (value.length === 19 && value <= '9223372036854775807'));
export const compare = (a, b) => a.length === b.length ? (a === b ? 0 : a < b ? -1 : 1) : a.length < b.length ? -1 : 1;
export const maximum = (a, b) => !a ? b : !b ? a : compare(a, b) >= 0 ? a : b;
export const scopeKey = (type, resource) => `${type}:${resource}`;
