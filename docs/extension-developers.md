# Code lens `showReferences` for extension developers

PHP Etymon code lenses emit a single command identifier:

```
editor.action.showReferences
```

The server does not provide a `php-etymon.showReferences` command, does not read a
`clientHandlesShowReferences` initialization option, and does not call `window/showDocument` for
code lenses. If your client cannot execute `editor.action.showReferences` directly, your extension
must convert the command and its arguments.

## Command contract

Every code lens command has three JSON arguments:

```json
{
  "title": "extends 2",
  "command": "editor.action.showReferences",
  "arguments": [
    "file:///workspace/src/Child.php",
    { "line": 12, "character": 4 },
    [
      {
        "uri": "file:///workspace/src/Parent.php",
        "range": {
          "start": { "line": 3, "character": 6 },
          "end": { "line": 3, "character": 12 }
        }
      }
    ]
  ]
}
```

- `arguments[0]` is the source document URI as a string.
- `arguments[1]` is an LSP `Position` (`line`/`character`, zero-based).
- `arguments[2]` is an array of LSP `Location` objects. `LocationLink` is not emitted.

All positions are zero-based LSP positions using the negotiated position encoding.

## What clients do with it

Support is not part of LSP; it is a per-client convention (see
[language-server-protocol#788](https://github.com/microsoft/language-server-protocol/issues/788)).

| Client | Behavior |
| --- | --- |
| Zed | Handles the command natively. `arguments[2]` is parsed as locations; the other arguments are ignored. |
| Theia | Registers a handler that parses `arguments[0]` as a URI and converts the position and locations to Monaco types. |
| Sublime Text LSP | Handles the command. `arguments[2]` is used; `Location` and `LocationLink` are accepted. |
| Neovim | No built-in handler. Register one with `vim.lsp.commands["editor.action.showReferences"]`; otherwise the command is forwarded to the server as `workspace/executeCommand`. |
| IntelliJ + LSP4IJ | Emulates the command and opens a usages popup from `arguments[2]`. |
| VS Code | Has the command, but it requires native `vscode.Uri`, `vscode.Position` and `vscode.Location` objects. Plain JSON arguments fail type validation. |
| Helix, Kate, Nova | Do not render LSP code lenses, so the command is never executed. |
| Emacs lsp-mode | Executes the command through `workspace/executeCommand` unless the command identifier is mapped to an Emacs function. |

## VS Code: convert the command in the extension

VS Code exposes `editor.action.showReferences` (currently an alias of
`editor.action.peekLocations`), but its handler asserts that the first argument is a `URI`
instance and the second is an internal `IPosition` (`lineNumber`/`column`, one-based). JSON coming
from the language server is not converted automatically, so the extension has to do it.

Use `vscode-languageclient` middleware to rewrite the command before VS Code executes it:

```ts
import * as vscode from 'vscode';
import { commands, Position, Range, Location } from 'vscode';
import { LanguageClient, CodeLens } from 'vscode-languageclient/node';

function convertCodeLens(lens: CodeLens, converter: any): CodeLens {
  const command = lens.command;
  if (!command || command.command !== 'editor.action.showReferences') {
    return lens;
  }

  const [uri, position, locations] = command.arguments as [string, any, any[]];
  lens.command = {
    ...command,
    command: 'php-etymon.showReferences',
    arguments: [
      vscode.Uri.parse(uri),
      converter.asPosition(position),
      locations.map((location) => converter.asLocation(location)),
    ],
  };
  return lens;
}

const client = new LanguageClient(/* ... */);
client.clientOptions.middleware = {
  provideCodeLenses: (document, token, next) =>
    next(document, token).then((lenses) =>
      lenses?.map((lens) => convertCodeLens(lens, client.code2ProtocolConverter)),
    ),
  resolveCodeLens: (lens, token, next) =>
    next(lens, token).then((resolved) =>
      resolved ? convertCodeLens(resolved, client.code2ProtocolConverter) : resolved,
    ),
};

// Register the command once, converting is already done above.
vscode.commands.registerCommand('php-etymon.showReferences', (uri, position, locations) => {
  return vscode.commands.executeCommand('editor.action.showReferences', uri, position, locations);
});
```

Notes:

- Convert with the client's `protocol2CodeConverter` (`asPosition`, `asLocation`); do not build
  the objects by hand.
- `Location` objects only; the server does not emit `LocationLink`.
- Keep the middleware on both `provideCodeLenses` and `resolveCodeLens`, otherwise resolved lenses
  keep the original command.
- If your client handles the command natively, no conversion is needed.
