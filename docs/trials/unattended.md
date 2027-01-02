# Unattended review trial

This fixture is confined to the isolated trial branch.

All seven required checks must pass on the same commit before a protected merge.

The factory verifies the merge event, both parents and the protected branch tip before recording completion.

Delegated reviews use separate service identities and keep all seven required checks on the reviewed commit.
