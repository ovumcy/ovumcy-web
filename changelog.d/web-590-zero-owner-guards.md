### Security

- **Day reads and the day delete refuse a missing owner.** The owner-keyed day lookups and the per-day delete now reject a zero owner id outright, as the other day writes already did, instead of running a query with no owner in it.
