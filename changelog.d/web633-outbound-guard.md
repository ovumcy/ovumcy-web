### Internal

- **Outbound connections are listed per declaration.** The egress guard now names every function that builds or drives an outbound client, with the destination it reaches (operator's PostgreSQL, operator's identity provider, an owner's webhook, the local health probe), and covers the PostgreSQL driver. `SECURITY.md` lists the same destinations and states that the software contacts nothing of the project's own.
