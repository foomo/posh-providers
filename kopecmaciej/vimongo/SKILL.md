#### Hazards

**This is an interactive terminal UI and it does not return.** The wrapped binary
is a full-screen TUI client for MongoDB; running it blocks until a human quits
and it needs a real terminal. It is not usable unattended - an agent that runs it
hangs rather than getting output.

**The profile decides which MongoDB server you are pointed at, and nothing marks
which one is production.** Documents can be edited and deleted from inside the
UI, so the blast radius is whatever the selected server's credentials allow.
Confirm the profile before handing the session to anyone.

**The profile `url` is only a hint.** The binary takes no URL on its command line;
it connects to a connection saved by name in its own config file. The URL is
exported as `VI_MONGO_URL` and reaches the server only if that connection sets
`url: $VI_MONGO_URL`. Otherwise the saved connection's own address is used, and
nothing reports the mismatch.

**`urlForward` starts a `kubectl port-forward`** on `urlForward.cluster`, else the
cluster named like the profile, left running on a crash. Without `CommandWithKubectl`
the profile fails with an error.

#### Behaviour

The profile name resolves to `--connection-name`, taken from `connection` or else
the profile name itself. An unknown profile fails with
`given profile not found: <name>`; an unknown connection fails inside the binary.

`configDir` is exported as `XDG_CONFIG_HOME` for the child process only. The binary
rewrites its config file when connections change in the UI, so set `configDir` to
keep that file with the project instead of the user's home directory.

Everything after the profile name is forwarded to the binary, including args and
flags after a `--` separator.

#### Configuration

The `profiles` map under the `vimongo` key holds the names this command accepts.
With `urlForward`, `url` is a template whose `{addr}` is replaced by the local
forward address; it defaults to `mongodb://{addr}/?directConnection=true`.

Field shapes: [`kopecmaciej/vimongo/config.schema.json`](https://raw.githubusercontent.com/foomo/posh-providers/main/kopecmaciej/vimongo/config.schema.json).

#### Examples

```bash
posh execute {{cmd}} local
```

#### References

- [vi-mongo](https://github.com/kopecmaciej/vi-mongo) - the MongoDB terminal UI this wraps
- [Provider README](https://github.com/foomo/posh-providers/blob/main/kopecmaciej/vimongo/README.md)
