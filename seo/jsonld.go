package seo

import "time"

// schema is the vocabulary every builder here uses.
const schema = "https://schema.org"

// Organization returns structured data for the organisation behind the
// site: its name, its address on the web, its logo and its profiles on other
// sites. Empty values are left out.
func Organization(name, url, logo string, sameAs ...string) map[string]any {
	v := map[string]any{"@context": schema, "@type": "Organization", "name": name, "url": url}
	if logo != "" {
		v["logo"] = logo
	}
	if len(sameAs) > 0 {
		v["sameAs"] = sameAs
	}
	return v
}

// WebSite returns structured data naming the site.
func WebSite(name, url string) map[string]any {
	return map[string]any{"@context": schema, "@type": "WebSite", "name": name, "url": url}
}

// ArticleData describes an article for Article.
type ArticleData struct {
	// Headline is the article's title.
	Headline string
	// URL is the article's absolute address.
	URL string
	// Image is the absolute address of its main picture.
	Image string
	// Author is the name of the person who wrote it.
	Author string
	// Published and Modified are when it first appeared and last changed.
	Published, Modified time.Time
}

// Article returns structured data for an article. Empty values are left out.
func Article(a ArticleData) map[string]any {
	v := map[string]any{"@context": schema, "@type": "Article", "headline": a.Headline, "mainEntityOfPage": a.URL}
	if a.Image != "" {
		v["image"] = a.Image
	}
	if a.Author != "" {
		v["author"] = map[string]any{"@type": "Person", "name": a.Author}
	}
	if !a.Published.IsZero() {
		v["datePublished"] = stamp(a.Published)
	}
	if !a.Modified.IsZero() {
		v["dateModified"] = stamp(a.Modified)
	}
	return v
}

// Crumb is one step of a breadcrumb trail.
type Crumb struct {
	// Name is what the step is called.
	Name string
	// URL is its absolute address.
	URL string
}

// BreadcrumbList returns structured data for the trail of pages above the
// current one, from the top down.
func BreadcrumbList(items ...Crumb) map[string]any {
	list := make([]map[string]any, 0, len(items))
	for i, c := range items {
		list = append(list, map[string]any{"@type": "ListItem", "position": i + 1, "name": c.Name, "item": c.URL})
	}
	return map[string]any{"@context": schema, "@type": "BreadcrumbList", "itemListElement": list}
}
