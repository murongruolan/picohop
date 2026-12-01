export const calls = []
const handlers = new Map()
let response = () => undefined
export function respond(fn) { response = fn }
export const Call = { async ByName(name, ...args) {
  calls.push({ name, args })
  return response(name, args)
} }
export const Events = { On(name, handler) {
  const listeners = handlers.get(name) || new Set()
  listeners.add(handler)
  handlers.set(name, listeners)
  return () => listeners.delete(handler)
} }
export function emit(name, data) {
  for (const handler of handlers.get(name) || []) handler({ name, data })
}
