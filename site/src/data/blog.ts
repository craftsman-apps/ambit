// Structured data of Blog posts. Docusaurus 3.10.2 writes a BlogPosting with a Person author by default
// (@docusaurus/plugin-content-blog structuredDataUtils). The Ambit Blog has one author, the project, so the
// swizzled StructuredData components use these helpers to write an Organization author instead, and FAQPage only
// for a post whose "Questions" section was extracted into metadata.faq.

export const SITE_URL = 'https://ambitproject.dev';
export const AUTHOR_NAME = 'The Ambit project';
export const AUTHOR_LOGO = `${SITE_URL}/brand/ambit-icon.svg`;

export type FaqItem = {q: string; a: string};

export function organizationLd(): Record<string, unknown> {
  return {
    '@type': 'Organization',
    name: AUTHOR_NAME,
    url: SITE_URL,
    logo: {'@type': 'ImageObject', url: AUTHOR_LOGO},
  };
}

export function blogPostingLd(input: {
  url: string;
  title: string;
  description: string;
  datePublished: string;
  imageUrl?: string;
  keywords?: string[];
  blogBasePath?: string;
  blogTitle?: string;
}): Record<string, unknown> {
  const {url, title, description, datePublished, imageUrl, keywords, blogBasePath, blogTitle} = input;
  return {
    '@type': 'BlogPosting',
    '@id': url,
    mainEntityOfPage: url,
    url,
    headline: title,
    name: title,
    description,
    datePublished,
    author: organizationLd(),
    ...(imageUrl ? {
      image: {
        '@type': 'ImageObject',
        '@id': imageUrl,
        url: imageUrl,
        contentUrl: imageUrl,
        caption: `title image for the blog post: ${title}`,
      },
    } : {}),
    ...(keywords && keywords.length ? {keywords} : {}),
    ...(blogBasePath ? {
      isPartOf: {
        '@type': 'Blog',
        '@id': `${SITE_URL}${blogBasePath}`,
        name: blogTitle ?? 'Blog',
      },
    } : {}),
  };
}

export function blogListLd(input: {
  url: string;
  title: string;
  description: string;
  posts: Record<string, unknown>[];
}): Record<string, unknown> {
  return {
    '@context': 'https://schema.org',
    '@type': 'Blog',
    '@id': input.url,
    mainEntityOfPage: input.url,
    headline: input.title,
    description: input.description,
    blogPost: input.posts,
  };
}

export function faqPageLd(items: FaqItem[]): Record<string, unknown> {
  return {
    '@context': 'https://schema.org',
    '@type': 'FAQPage',
    mainEntity: items.map(({q, a}) => ({
      '@type': 'Question',
      name: q,
      acceptedAnswer: {'@type': 'Answer', text: a},
    })),
  };
}
