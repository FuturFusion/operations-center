# Set up the web UI

You log in to the web UI with a client certificate or with OIDC (OpenID
Connect). This tutorial sets up the login with a client certificate.

## Certificate based authentication

Open `https://<address>/ui/` in your web browser. Replace `<address>` with the
address of Operations Center, for example `192.0.2.100:8443`. To install
Operations Center, see
[Deploy Operations Center and an Incus cluster](./deploy-incusos-cluster.md).

Before you log in, the web UI looks like this:

![Operations Center UI - Not logged in](../images/tutorial-setup-operations-center-ui-not-logged-in.png)

The steps use the client certificate of the `operations-center` CLI in
`~/.config/operations-center/`. See
[Remote access](../getting-started/access.md#remote-access-command-line) for
the directory on other operating systems. You can also use an Incus client
certificate from `~/.config/incus/`.

1. Get the fingerprint of the client certificate:

   ```bash
   openssl x509 -noout -fingerprint -sha256 -in ~/.config/operations-center/client.crt
   ```

   The fingerprint is the value after `Fingerprint=`.

1. Trust the certificate in Operations Center.

   Skip this step if Operations Center already trusts the certificate, for
   example because you added it to the installation image.

   On a client that Operations Center already trusts, run:

   ```bash
   operations-center system security edit
   ```

   Add the fingerprint to `trusted_tls_client_cert_fingerprints`. Operations
   Center accepts the fingerprint with or without colons:

   ```yaml
   trusted_tls_client_cert_fingerprints:
     - E7:1A:68:E0:B7:1A:5F:C0:A3:38:36:C0:AE:E0:6F:AD:4A:23:53:18:9D:8A:09:D4:95:14:1F:94:82:5C:A2:01
   ```

   You can also add the full certificate to `trusted_tls_client_certificates`.
   See [Trust more clients](../getting-started/access.md#trust-more-clients).

1. Convert the certificate and the key to one PKCS#12 file (`.pfx`):

   ```bash
   openssl pkcs12 -export -in ~/.config/operations-center/client.crt -inkey ~/.config/operations-center/client.key -out ~/client.pfx -name "Operations Center client certificate"
   ```

   OpenSSL asks for a password for the file.

1. Import the `.pfx` file into your web browser. The steps depend on the
   browser:

   `````{tabs}
   ````{group-tab} Firefox
   1. Open this address:

      ```
      about:preferences#privacy
      ```

   2. Scroll down to the certificates section and click *View Certificates*.
   3. Select *Your Certificates* and click *Import*.
   4. Select the `.pfx` file. Enter its password, or leave the field empty if
      it has none.
   ````

   ````{group-tab} Chrome (Linux)
   1. Open this address:

      ```
      chrome://settings/certificates
      ```

   2. Click *Import* and select the `.pfx` file. Enter its password, or leave
      the field empty if it has none.
   ````

   ````{group-tab} Chrome (Windows)
   1. Open this address:

      ```
      chrome://settings/security
      ```

   2. Scroll down to *Advanced* and click *Manage device certificates*.
   3. In the certificate dialog, click *Import...* and then *Next*.
   4. Select the `.pfx` file. Enter its password, or leave the field empty if
      it has none.
   5. Click *Next*.
   6. Select *Automatically select the certificate store*, click *Next* and
      then *Finish*.
   ````

   ````{group-tab} Edge
   1. Open this address:

      ```
      edge://settings/security
      ```

   2. Scroll down to *Security* and click *Manage certificates*.
   3. In the certificate dialog, click *Import...* and then *Next*.
   4. Select the `.pfx` file. Enter its password, or leave the field empty if
      it has none.
   5. Click *Next*.
   6. Select *Automatically select the certificate store*, click *Next* and
      then *Finish*.
   ````

   ````{group-tab} macOS
   ```{note}
   macOS imports the `.pfx` file only if it has a password.
   ```

   1. Open the Keychain Access app and select the login keychain.
   2. Drag the `.pfx` file onto the Keychain Access app.
   3. Enter the password of the `.pfx` file. If macOS asks for the password of
      the keychain, enter your login password.
   ````

   `````

1. Open the web UI again. When the browser asks for a certificate, select the
   imported client certificate.

   Do not click *Log in*. The *Log in* link starts the OIDC login and is not
   needed for certificate based authentication.

You are now logged in to the web UI:

![Operations Center UI - Logged in](../images/tutorial-setup-operations-center-ui-logged-in.png)
