export function useNativeResize(host, floatKind) {
  if (floatKind || !host.chrome?.webview?.postMessage) return

  const runtime = host._wails
  const setResizable = runtime?.setResizable
  if (typeof setResizable !== 'function') return

  // Wails beta.28 also adds JS resize edges to the content of framed Windows.
  // Keep WS_THICKFRAME; only disable the WebView shim, including on runtime ready.
  runtime.setResizable = () => setResizable(false)
  runtime.setResizable()
}
