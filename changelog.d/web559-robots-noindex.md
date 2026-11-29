### Changed

- **Every response now asks search engines to stay out.** The server sends `X-Robots-Tag: noindex, nofollow` on all answers (previously `noindex` on the not-found page and the `.ics` feed only), and serves `/robots.txt` disallowing every path.
