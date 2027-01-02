### Internal

- The patch coverage gate no longer says "OK" when it had nothing to judge. It refuses to answer while a Go file is not committed and when the commits since the base change no file, and says "nothing to cover" for a change without a Go line to measure, such as one of documents only.
