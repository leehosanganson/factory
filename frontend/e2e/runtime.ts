export type Runtime = { url: string; token: string; submitterToken: string; operatorPassword?: string };

// dashboardRuntimeFile names the runtime file of this worker's own fixture server. Each worker slot has one
// server, so tests that change server state never share it with a test running at the same time.
export function dashboardRuntimeFile(info: { config: { metadata: Record<string, unknown> }; parallelIndex: number }): string {
  const files = info.config.metadata.dashboardRuntimeFiles;
  const file = Array.isArray(files) ? files[info.parallelIndex] : undefined;
  if (typeof file !== 'string') throw new Error(`No fixture server for worker ${info.parallelIndex}; set FACTORY_E2E_WORKERS instead of --workers`);
  return file;
}
