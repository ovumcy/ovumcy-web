### Fixed

- **Closing the dashboard during a save keeps newer entries.** Un-ticking the period or clearing the temperature while the previous save was still on its way could remove a cycle start or measurement details entered elsewhere in the meantime. Such a change is now refused, unless the save on its way changes the same thing.
- **Clearing a temperature keeps a newer exclusion.** A page that did not show that the reading had since been excluded can no longer clear it.
