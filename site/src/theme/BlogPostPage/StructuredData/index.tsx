import type {ReactNode} from 'react';
import Head from '@docusaurus/Head';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import {useBaseUrlUtils} from '@docusaurus/useBaseUrl';
import {useBlogMetadata, useBlogPost} from '@docusaurus/plugin-content-blog/client';
import {blogPostingLd, faqPageLd, type FaqItem} from '@site/src/data/blog';

// Swizzled from @theme/BlogPostPage/StructuredData: the default writes a Person author for every post, and has no
// FAQPage. The Blog author is one Organization ("The Ambit project"); posts with a Questions section get FAQPage.
export default function BlogPostStructuredData(): ReactNode {
  const {siteConfig} = useDocusaurusContext();
  const {withBaseUrl} = useBaseUrlUtils();
  const blogMetadata = useBlogMetadata();
  const {assets, metadata, frontMatter} = useBlogPost() as any;
  const image = assets?.image ?? frontMatter?.image;
  const tags = (metadata.tags ?? []).map((t: {label: string}) => t.label);
  const url = `${siteConfig.url}${metadata.permalink}`;
  const posting = {
    '@context': 'https://schema.org',
    ...blogPostingLd({
      url,
      title: metadata.title,
      description: metadata.description ?? '',
      datePublished: new Date(metadata.date).toISOString(),
      imageUrl: image ? withBaseUrl(image, {absolute: true}) : undefined,
      keywords: frontMatter?.keywords ?? (tags.length ? tags : undefined),
      blogBasePath: blogMetadata?.blogBasePath ?? undefined,
      blogTitle: blogMetadata?.blogTitle ?? undefined,
    }),
  };
  const faq: FaqItem[] = Array.isArray(metadata.faq) ? metadata.faq : [];
  return (
    <Head>
      <script type="application/ld+json">{JSON.stringify(posting)}</script>
      {faq.length > 0 && (
        <script type="application/ld+json">{JSON.stringify(faqPageLd(faq))}</script>
      )}
    </Head>
  );
}
