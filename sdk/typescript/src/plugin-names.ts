// Shared syntax only: runner methods and daemon services have separate dispatchers.
export const pluginNamePattern = /^[a-z][a-z0-9-]{0,63}$/;

export function validRPCMethodName(name: unknown): name is string {
  return typeof name === "string" && /^[A-Za-z][A-Za-z0-9_.-]{0,127}$/.test(name) && !name.startsWith("rpc.");
}
