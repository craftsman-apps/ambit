import type {ReactNode} from 'react';
import {useBlogPost} from '@docusaurus/plugin-content-blog/client';

// Swizzled from @theme/BlogPostItem/Header/Authors: the Blog byline reads "By the Ambit project" (the default shows
// the author name alone). The Ambit logo comes from the single entry in authors.yml.
export default function BlogPostItemHeaderAuthors(): ReactNode {
  const {metadata, assets} = useBlogPost() as any;
  const author = metadata.authors?.[0];
  if (!author) return null;
  const image = assets?.authorsImageUrls?.[0] ?? author.imageURL;
  const name = String(author.name ?? 'The Ambit project').replace(/^The\s+/, '');
  return (
    <div className="blog-byline">
      {image && <img src={image} alt="" width={22} height={22} />}
      <span>{`By the ${name}`}</span>
    </div>
  );
}
