### Fixed

- **An outdated symptom form no longer puts an old name or icon back.** Saving a custom symptom from a
  Settings page left open now writes only the name or icon changed on that page. Changing one that was also
  changed elsewhere since is refused: nothing is written, what was typed stays in the form, the card shows the
  current values, and saving again replaces them. A script that sends neither `base_name` nor `base_icon` is
  handled as before.
