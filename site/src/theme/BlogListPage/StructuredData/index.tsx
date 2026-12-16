import type {ReactNode} from 'react';
import Head from '@docusaurus/Head';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import {useBaseUrlUtils} from '@docusaurus/useBaseUrl';
import {blogListLd, organizationLd} from '@site/src/data/blog';

// Swizzled from @theme/BlogListPage/StructuredData: the default writes a Person author in every BlogPosting of a
// Blog list. The Ambit Blog has one Organization author ("The Ambit project").
export default function BlogListStructuredData(props: any): ReactNode {
  const {siteConfig} = useDocusaurusContext();
  const {withBaseUrl} = useBaseUrlUtils();
  const {metadata, items} = props;
  const url = `${siteConfig.url}${metadata.permalink}`;
  const posts = (items ?? []).map(({content}: any) => {
    const {metadata: postMeta, assets, frontMatter} = content;
    const image = assets?.image ?? frontMatter?.image;
    const tags = (postMeta.tags ?? []).map((t: {label: string}) => t.label);
    const postUrl = `${siteConfig.url}${postMeta.permalink}`;
    const keywords = frontMatter?.keywords ?? (tags.length ? tags : undefined);
    return {
      '@type': 'BlogPosting',
      '@id': postUrl,
      mainEntityOfPage: postUrl,
      url: postUrl,
      headline: postMeta.title,
      name: postMeta.title,
      description: postMeta.description ?? '',
      datePublished: new Date(postMeta.date).toISOString(),
      author: organizationLd(),
      ...(image ? {
        image: {
          '@type': 'ImageObject',
          '@id': withBaseUrl(image, {absolute: true}),
          url: withBaseUrl(image, {absolute: true}),
          contentUrl: withBaseUrl(image, {absolute: true}),
          caption: `title image for the blog post: ${postMeta.title}`,
        },
      } : {}),
      ...(keywords ? {keywords} : {}),
    };
  });
  const ld = blogListLd({
    url,
    title: metadata.blogTitle,
    description: metadata.blogDescription,
    posts,
  });
  return (
    <Head>
      <script type="application/ld+json">{JSON.stringify(ld)}</script>
    </Head>
  );
}
