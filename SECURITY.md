# Security

Please report a vulnerability privately, through **Security > Report a vulnerability** on this repository, not in a public issue. Only the latest release gets fixes.

What Saerok promises, so that breaking it counts:

- `saerok serve` answers only over Tailscale, only to the owner and the people or tags let in, and only what their role allows.
- `saerok ui` answers only the browser that opened its one-time link.
- A website you visit cannot read or change your documents through either.
- Text in a document cannot run code in the web page.
- An erased document leaves no text in the database files.

Someone who can already read your files or act as your user on the computer is outside this.
