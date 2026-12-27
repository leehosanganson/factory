import { useEffect, useRef, useState } from 'react';
import { announce } from './announcer';
import './asset-tag.css';

// AssetTag says what an open asset is and its lasting ID, such as "Decision A-142". Pressing the ID copies it. The ID's place
// is kept while it is unknown, so nothing beside it moves when it comes.
export function AssetTag({ type, id }: { type: string; id?: string }) {
  const [copied, setCopied] = useState(false);
  const word = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(false), 2000);
    return () => window.clearTimeout(timer);
  }, [copied]);

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      announce('Copied');
    } catch {
      // A page without HTTPS may not copy. The ID is selected instead, ready to copy by hand.
      if (word.current) window.getSelection()?.selectAllChildren(word.current);
      announce('Could not copy. The ID is selected.', 'assertive');
    }
  }

  return <div className="asset-tag">
    <span>{type}</span>
    {id ? <button type="button" className="asset-tag-id" aria-label={`Copy ${id}`} title={`Copy ${id}`} data-copied={copied || undefined} onClick={() => void copy(id)}>
      <span ref={word}>{id}</span><span aria-hidden="true">Copied</span>
    </button> : <span className="asset-tag-id" aria-hidden="true"><span/><span>Copied</span></span>}
  </div>;
}
