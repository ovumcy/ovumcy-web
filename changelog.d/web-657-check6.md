### Fixed

- **Closing the dashboard during a save keeps newer entries.** Un-ticking the period or clearing the temperature while the previous save was still on its way could remove a cycle start or measurement details entered elsewhere in the meantime. Such a change is now refused, unless the save on its way changes the same thing.
