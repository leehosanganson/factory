import type { PageInfo } from './notebook-api';
import { PageTypeMark } from './page-type-mark';

export function BookContents({ pages }: { pages: PageInfo[] }) {
  if (!pages.length) return null;
  return <div className="book-contents">
    {pages.map(page => <div key={page.file}>
      <PageTypeMark type={page.type}/><span title={page.title || page.file}>{page.title || page.file}</span>
    </div>)}
  </div>;
}
