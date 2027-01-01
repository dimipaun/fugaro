# Phone access

One switch decides whether phones may join a project and connect to it. It is off until an admin turns it on, and it holds for every machine.

## Turn it on (**per installation**)

```bash
fugaro settings set mobile.enabled true
fugaro update
```

The first command records the choice. The second is needed only where the project's public sign-in service does not run yet; every update keeps it running, for `fugaro login` too. A coding agent's session cannot turn phones on; it can run the update.

## Turn it off (**per installation**)

```bash
fugaro settings set mobile.enabled false
```

- At once, no phone can join: pairings, codes, invitations and restores are refused.
- Within about an hour, paired phones lose access. The app says phone access is turned off and keeps its place.
- Nothing of theirs is deleted. Turn it on again and they reconnect with no new invitation, unless it was off for more than 30 days.
- The public service stays: people sign in on their computers through it.

Any admin can turn it off, from any session. To cut off one person's phone and all their computers, run `fugaro pair revoke`.

## Check it (**per installation**)

```bash
fugaro settings mobile.enabled
```

The state says when the service does not obey the switch until the next `fugaro update`. `fugaro doctor` says so too.

## After a break-in at the public service (**per installation**)

The public service's own database sign-in may outlive the break-in. To end it:

1. Wait about two hours after the clean version serves. What the old one held can sign in anew for about an hour, and that sign-in works for about an hour more.
2. In the Firebase console, open **Authentication → Users** and delete the user `s~mobile`.

The service signs in again by itself. This ends that one sign-in and nothing else.
