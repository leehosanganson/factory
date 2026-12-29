import { useEffect, useState } from 'react';
import { follow, noteNews } from './asset-news';
import { notebookCall, type VersionList } from './notebook-api';
import { newestChange, type Change } from './version-makers';

// useNoteChange follows the versions of an open note, so a change by somebody else shows without a reload. The words
// stay as they are until the newer version is read.
export function useNoteChange(name: string, file: string, listed?: string): Change {
  const path = `/${encodeURIComponent(name)}/pages/${encodeURIComponent(file)}/history`;
  const [read, setRead] = useState<{ path: string; version?: VersionList['versions'][number] }>();
  useEffect(() => {
    let active = true;
    const load = () => notebookCall<VersionList>(path).then(({ versions }) => { if (active) setRead({ path, version: versions[0] }); });
    // Without its versions a note shows the time of its file, and no name.
    void load().catch(() => {});
    const stop = follow(noteNews, async names => { if (!names || names.includes(name)) await load(); });
    return () => { active = false; stop(); };
  }, [path, name]);
  return newestChange(listed, read?.path === path ? read.version : undefined);
}
