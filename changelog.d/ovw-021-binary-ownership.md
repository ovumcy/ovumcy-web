### Security
- The server binary in the image is owned by root (`0755`), so the runtime user cannot overwrite `/app/ovumcy` in a container started without a read-only root filesystem.
