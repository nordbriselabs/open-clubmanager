---
routes:
  - /users
---

# User management

Here **administrators** create the accounts used to log in to this Open ClubManager.

![User management](../assets/screenshots/users.png){ .screenshot }

## Creating a user

1. Click **Create User**.
2. Enter the email address, an initial password (at least 8 characters) and the [role](../erste-schritte/rollen.md).
3. Share the login details with the person in a secure way.

Each email address can belong to only one account – the administrator's address from the setup can't be used a second time either. Upper and lower case don't matter.

## Changing the role and deleting users

Use the actions in the list to change the role or delete an account. Deleted accounts can no longer log in; their changes remain visible in the [history](verlauf.md).

### Deleting a user when you collaborate { #benutzer-loschen-zusammenarbeit }

When [collaboration](../zusammenarbeit/index.md) is turned on, the password of **one** account protects this computer's device key. Usually it is the account you used to set up or join the club. If you want to delete this account, or if the app does not know which one it is, it asks you first.

**The key is open** because the account has logged in since the app was last started. Then you take it over:

1. Click **Delete** next to the user and confirm.
2. Enter **your own** password and click **Take over and delete**. If taking over does not work, the user is not deleted.
3. From now on, **your** account has to log in first after every start of the app. Before that, other accounts on this computer cannot change or sync the club data either.

You cannot delete your own account this way. Another administrator does that.

!!! warning "Older copies of the key file"
    After taking over, only your password opens the key on this computer. A **copy** of the key file from before, for example in a backup of the computer, can still be opened with the password of the deleted account. The same applies to the keys of earlier entries of this computer in the device list. Keep this in mind when somebody leaves the board. If the person could have such a file, only removing the entry of this device and adding it again helps for sure. Send your own changes first. The steps are described under [Does somebody know your old password?](../erste-schritte/anmelden.md#altes-passwort-bekannt)

**The key is locked.** Then nobody can take it over. Cancel the deletion. First log in with the account in question and then with your own again. Do not close the app in between. Then continue as above.

!!! danger "Deleting anyway"
    If you delete the account while the key is locked, the key stays locked. Members, finances, inventory and events can then no longer be changed on this computer, bank details and reports are missing, and nothing is synced any more. Changes not sent yet never reach the others; the window shows how many there are. The emergency key does not help on this computer either. A pending request to join or a recovery that was started can neither be continued nor ended.

**Has the account already been deleted, and is the key locked?** If somebody still knows the old password, the key can be opened again:

1. Create a new account with exactly the **old password**. The role **Read Only** is enough.
2. Log in with this account and then with your own again. Do not close the app in between.
3. Delete the new account again and take over the key as described above.

!!! info "Users or collaboration?"
    User accounts only apply to **this one device**, e.g. when several people share a club PC. If several people should work on **their own devices**, use [collaboration](../zusammenarbeit/index.md).
