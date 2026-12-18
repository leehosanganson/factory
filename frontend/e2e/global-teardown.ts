import { readFile, rm } from 'node:fs/promises';
import { dirname } from 'node:path';
import type { FullConfig } from '@playwright/test';

export default async function globalTeardown(config: FullConfig) {
  const runtimeFiles: unknown = config.metadata.dashboardRuntimeFiles;
  if (!Array.isArray(runtimeFiles) || runtimeFiles.length === 0) return;
  try {
    for (const runtimeFile of runtimeFiles) {
      let runtime: { fixture_pid?: number; server_pid?: number };
      try {
        runtime = JSON.parse(await readFile(runtimeFile, 'utf8'));
      } catch (error) {
        // A server that never started has no runtime file.
        if ((error as NodeJS.ErrnoException).code === 'ENOENT') continue;
        throw error;
      }
      for (const pid of [runtime.server_pid, runtime.fixture_pid]) {
        if (typeof pid !== 'number' || !Number.isSafeInteger(pid) || pid <= 1) continue;
        try {
          process.kill(pid, 'SIGTERM');
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
        }
      }
    }
  } finally {
    await rm(dirname(runtimeFiles[0]), { recursive: true, force: true });
  }
}
