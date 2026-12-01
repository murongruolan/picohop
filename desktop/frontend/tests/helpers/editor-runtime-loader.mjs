// Keep api.js real: only the host bridge and extension resolution are adapted.
export async function resolve(specifier, context, nextResolve) {
  if (specifier === '@wailsio/runtime') {
    return nextResolve(new URL('../fixtures/editor-runtime.mjs', import.meta.url).href, context)
  }
  if (specifier.startsWith('.') && !/\.[cm]?js$/.test(specifier)) specifier += '.js'
  return nextResolve(specifier, context)
}
