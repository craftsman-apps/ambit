import type {ReactNode} from 'react';
import Link from '@docusaurus/Link';
import {useLocation} from '@docusaurus/router';
import {useBlogPost} from '@docusaurus/plugin-content-blog/client';
import BlogPostItemContainer from '@theme/BlogPostItem/Container';
import BlogPostItemHeader from '@theme/BlogPostItem/Header';
import BlogPostItemContent from '@theme/BlogPostItem/Content';
import BlogPostItemFooter from '@theme/BlogPostItem/Footer';
import TagsListInline from '@theme/TagsListInline';

// Swizzled from @theme/BlogPostItem. The Blog list shows each post's description (the two-sentence summary) and
// tags instead of its full text, and a post shows its tags below the byline. The Releases blog keeps the default
// layout (each version in full on the list).
function formatDate(date: string): string {
  return new Intl.DateTimeFormat('en-US', {
    day: 'numeric', month: 'long', year: 'numeric', timeZone: 'UTC',
  }).format(new Date(date));
}

function BlogCard({metadata}: {metadata: any}): ReactNode {
  return (
    <article className="blog-card">
      <header className="blog-card-header">
        <h2 className="blog-card-title"><Link to={metadata.permalink}>{metadata.title}</Link></h2>
        <time className="blog-card-date" dateTime={metadata.date}>{formatDate(metadata.date)}</time>
      </header>
      {metadata.description && <p className="blog-card-summary">{metadata.description}</p>}
      {metadata.tags?.length > 0 && (
        <div className="blog-card-tags"><TagsListInline tags={metadata.tags} /></div>
      )}
    </article>
  );
}

export default function BlogPostItem({children, className}: {children: ReactNode; className?: string}): ReactNode {
  const {metadata, isBlogPostPage} = useBlogPost();
  const {pathname} = useLocation();
  const isBlog = pathname === '/blog' || pathname.startsWith('/blog/');
  if (isBlog) {
    if (!isBlogPostPage) return <BlogCard metadata={metadata} />;
    return (
      <BlogPostItemContainer className={className}>
        <BlogPostItemHeader />
        {metadata.tags?.length > 0 && (
          <div className="blog-post-tags"><TagsListInline tags={metadata.tags} /></div>
        )}
        <BlogPostItemContent>{children}</BlogPostItemContent>
      </BlogPostItemContainer>
    );
  }
  return (
    <BlogPostItemContainer className={!isBlogPostPage ? 'margin-bottom--xl' : className}>
      <BlogPostItemHeader />
      <BlogPostItemContent>{children}</BlogPostItemContent>
      <BlogPostItemFooter />
    </BlogPostItemContainer>
  );
}
