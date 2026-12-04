### Security

- **htmx refuses an answer that declares a shadow root** (`<template shadowrootmode>` or the older `shadowroot`), as it already refuses one carrying a `<script>`. The app never sends one; a swap that carries one fails instead of attaching markup that htmx's script handling and the page's guards do not see.
