//go:build !ios && !android

package kongd

import (
	"html/template"
	"net/http"
	"strings"
)

const artideckLANLibraryScript = `(() => {
  const input = document.getElementById("q");
  const refresh = document.getElementById("refresh");
  if (refresh) refresh.addEventListener("click", () => window.location.reload());
  if (!input) return;
  const sections = Array.from(document.querySelectorAll("section[data-project]"));
  const empty = document.getElementById("no-match");
  const filter = () => {
    const q = input.value.trim().toLowerCase();
    let shown = 0;
    for (const sec of sections) {
      let secShown = 0;
      for (const li of sec.querySelectorAll("li[data-search]")) {
        const match = !q || (li.dataset.search || "").includes(q);
        li.hidden = !match;
        if (match) secShown++;
      }
      sec.hidden = secShown === 0;
      shown += secShown;
    }
    if (empty) empty.hidden = shown > 0 || !q;
  };
  input.addEventListener("input", filter);
})();`

var artideckLANLibraryPage = template.Must(template.New("Artideck library").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Artideck</title>
<style>
:root { color-scheme: light dark; font: 100%/1.5 system-ui, -apple-system, sans-serif; }
body { background: Canvas; color: CanvasText; margin: 0; }
main { max-width: 56rem; margin: 0 auto; padding: clamp(1.25rem, 5vw, 3.5rem); }
header { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: .75rem; margin-bottom: 1.5rem; }
h1 { font-size: 1.85rem; margin: 0; letter-spacing: -.04em; }
.controls { display: flex; align-items: center; gap: .5rem; flex: 1 1 14rem; max-width: 24rem; }
input[type="search"] { flex: 1 1 auto; min-width: 0; padding: .45rem .75rem; border-radius: .5rem; border: 1px solid color-mix(in srgb, CanvasText 20%, Canvas); background: Canvas; color: CanvasText; font: inherit; font-size: .9rem; }
button { padding: .45rem .8rem; border-radius: .5rem; border: 1px solid color-mix(in srgb, CanvasText 20%, Canvas); background: color-mix(in srgb, CanvasText 5%, Canvas); color: CanvasText; font: inherit; font-size: .875rem; cursor: pointer; }
button:hover { background: color-mix(in srgb, CanvasText 10%, Canvas); }
h2 { font-size: .95rem; font-weight: 600; margin: 1.5rem 0 .5rem; opacity: .8; }
section { border-top: 1px solid color-mix(in srgb, CanvasText 14%, Canvas); }
ul { display: grid; gap: .375rem; padding: 0; margin: 0 0 1.5rem; list-style: none; }
a { display: flex; align-items: center; gap: .625rem; overflow-wrap: anywhere; padding: .625rem .75rem; border-radius: .5rem; color: CanvasText; text-decoration: none; }
a:hover, a:focus-visible { background: color-mix(in srgb, CanvasText 7%, Canvas); }
.badge { flex: 0 0 auto; font-size: .72rem; font-weight: 600; text-transform: uppercase; letter-spacing: .03em; padding: .15rem .45rem; border-radius: .35rem; background: color-mix(in srgb, CanvasText 9%, Canvas); opacity: .82; }
.title { flex: 1 1 auto; min-width: 0; }
.empty { opacity: .65; margin-top: 1.5rem; }
</style>
</head>
<body><main>
<header>
<h1>Artideck</h1>
{{if .Projects}}<div class="controls"><input id="q" type="search" placeholder="{{.SearchPlaceholder}}" autocomplete="off"><button id="refresh" type="button">{{.RefreshLabel}}</button></div>{{end}}
</header>
{{range .Projects}}<section data-project="{{.Name}}"><h2>{{.Name}}</h2><ul>
{{range .Artifacts}}<li data-search="{{.Search}}"><a href="{{.Path}}"><span class="badge">{{.Kind}}</span><span class="title">{{.Title}}</span></a></li>{{end}}
</ul></section>{{else}}<p class="empty">{{.Empty}}</p>{{end}}
<p id="no-match" class="empty" hidden>{{.Empty}}</p>
</main>
<script src="/_kong_artideck_library.js"></script>
</body></html>`))

func (m *ExtensionManager) serveArtideckLANLibrary(w http.ResponseWriter, r *http.Request, b *artideckLANBinding, up artideckLANUpstream) {
	items, err := m.refreshArtideckLANCatalog(r.Context(), b, up)
	if err != nil {
		artideckLANUnavailable(w, r)
		return
	}
	type libraryItem struct {
		Path, Title, Kind, Search string
	}
	type project struct {
		Name      string
		Artifacts []libraryItem
	}
	lang := artideckLANLanguage(r)
	tx := artideckLANMessages(r)
	searchPlaceholder, refreshLabel := "Filter artifacts…", "Refresh"
	if lang == "zh-Hans" {
		searchPlaceholder, refreshLabel = "筛选产物…", "刷新"
	}
	page := struct {
		Lang, Empty, SearchPlaceholder, RefreshLabel string
		Projects                                     []project
	}{
		Lang:              lang,
		Empty:             tx.ExtArtideckLANLibraryEmpty(),
		SearchPlaceholder: searchPlaceholder,
		RefreshLabel:      refreshLabel,
	}
	groups := make(map[string]int)
	for _, item := range items {
		i, ok := groups[item.source.projectID]
		if !ok {
			i = len(page.Projects)
			groups[item.source.projectID] = i
			page.Projects = append(page.Projects, project{Name: item.source.name})
		}
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = item.Slug
		}
		search := strings.ToLower(item.source.name + " " + item.Kind + " " + title + " " + item.Slug)
		page.Projects[i].Artifacts = append(page.Projects[i].Artifacts, libraryItem{
			Path: item.Path, Title: title, Kind: item.Kind, Search: search,
		})
	}
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = artideckLANLibraryPage.Execute(w, page)
}
