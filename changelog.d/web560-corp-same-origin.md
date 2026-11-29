### Changed

- **Responses now carry `Cross-Origin-Resource-Policy: same-origin`.** Another site can no longer load the instance's pages, API answers or assets as a subresource. A proxy or page that embeds the instance's assets from a different origin would need its own exception.
