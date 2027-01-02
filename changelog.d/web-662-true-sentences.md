### Changed

- **A start refused because the folder of the fence file is missing says so.** With `CALENDAR_FEED_FENCE_PATH`
  pointing into a directory that does not exist, the refusal showed the system's error about a temporary file
  nobody had named. It now names the directory and says what to do: mount the volume that belongs there, or,
  if the server has never had a fence, create the directory. The server still does not create it itself.
