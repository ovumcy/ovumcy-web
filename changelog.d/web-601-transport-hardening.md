### Security

- **The request log masks a `:`-prefixed path segment.** On a request no route matched, `/calendar/feed/:<token>.ics` logged the feed token verbatim; a raw path's segments are now masked whatever they start with, and only a registered route's template keeps its parameter names.
- **The htmx shadow-root guard parses the answer.** `ovumcy-htmx` decides whether an answer declares a shadow root from the tree the HTML parser builds, nested templates included, instead of scanning the markup.
- **CSV export guards every item of a joined list.** Cycle factors and other symptoms are neutralised item by item, so a `;`-separated import that splits the cell starts no formula.
- **A refused language switch reads `next` from a plain form only.** A multipart or `Content-Encoding` body is no longer parsed for the back link; the link falls back to `/`.

### Changed

- German and French copy on the sex-activity chart and two statistics hints uses the formal address the rest of those locales uses.
