### Documentation

- **Secret file under rootless Docker or Podman.** The self-hosted guide now gives the `chown` for the application secret file when the container runs in a user namespace (`podman unshare chown 10001:10001`, or the `/etc/subuid` offset for rootless Docker), and a one-line check that uid `10001` can read it before the first start. The plain `chown 10001` leaves the file unreadable there and the app refuses to start.
