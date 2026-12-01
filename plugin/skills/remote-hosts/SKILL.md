---
name: remote-hosts
description: Run commands or move files on a remote host over ssh. Use for anything that would need ssh, scp, sftp or rsync to a server (checking a service, reading remote logs, deploying, copying files). Every remote call goes through `berth exec`; direct ssh is refused by a hook.
---

# Remote hosts go through berth

berth is the user's SSH client over `~/.ssh/config`. You have no terminal to
touch a YubiKey or type a PIN on, so you never authenticate: you ride a
control master the user opened. A hook denies `ssh`, `scp`, `sftp` and
rsync-over-ssh called directly.

## Find the host

```sh
berth ls -l    # alias  environment  tags  socket-up|no-socket
```

Use the alias exactly as listed. A host that is not in the list is not
reachable through berth: ask the user rather than guessing a hostname.

## Run a command

```sh
berth exec <alias> -- <command>
```

- Arguments are joined and parsed by the remote shell, as with ssh. Quote
  anything with pipes, redirects or globs meant for the remote side:
  `berth exec web-1 -- 'journalctl -u app -n 50 | grep ERROR'`.
- stdin, stdout and the exit status are the remote command's. Exit 255 is
  berth or ssh failing, not the command.
- There is no tty: no `sudo` that asks a password, no editors, no `top`.
  Use `sudo -n`, `top -b -n1`, and so on.
- Write the alias literally. A variable or a loop over `berth ls` hides
  the host from the hook, which then asks the user every time.

## When no control socket is open

Inside slosh, `berth exec` opens a floating pane with berth's connection
screen and waits (up to 5 minutes) for the user to authenticate, then runs
the command. Say that you are waiting on them. Elsewhere it fails and tells
you what the user has to run (`berth master <alias>`): pass that on, do not
look for another way in.

If the user pulls their security key, the sockets close. That is them
withdrawing access, not an error to work around.

## Production

`berth exec` prints `berth: PROD · <alias>` on stderr for a production
host, and the hook asks the user before each such command. Keep them
few and legible: one command per call, read-only unless the user asked
for a change, and say what a command will do before running it.

## Files

```sh
rsync -av -e 'berth exec' ./dist/ <alias>:/srv/www/      # either direction
berth exec <alias> -- 'cat /etc/app/config.yml' > config.yml
berth exec <alias> -- 'cat > /tmp/patch.diff' < patch.diff
```

Leave the user out of the rsync remote (`<alias>:path`, not
`user@<alias>:path`): the config already names it.

## Not covered

`git` over ssh (push, pull, clone) is not berth's business and works as
usual. Editing `~/.ssh/config` is done in berth by the user.
