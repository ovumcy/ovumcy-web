### Fixed

- **"Saved", "exported" and "restored" appear only when Ovumcy itself answered.** A sign-in or maintenance
  page of a proxy in front of Ovumcy can arrive from the same address with status 200. The page took it
  for a success: an entry counted as saved and was not sent again, and the page itself was handed over as
  the export file. Every answer of the API now carries the header `X-Ovumcy-Answer`, and a success
  without it counts as no answer, with the entry kept on the page. A proxy that drops response headers
  it does not know must let this one through.
- **Leaving the dashboard asks while an entry has not been sent yet.** The dashboard saves two seconds
  after the last change. Closing the page within them sent the entry, but a refusal was seen by nobody,
  for example when the same field had been changed on another device.
