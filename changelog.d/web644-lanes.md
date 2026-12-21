### Fixed

- **Printing a page in the dark theme prints it light.** The print stylesheet reset the page surfaces, but buttons, chips and links kept their dark-theme fills, so a printed Today page could show dark buttons with near-black text. The page now switches to the light theme for the print and back afterwards.
