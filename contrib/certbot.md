# Setting up Certbot for Nubbe

If you are using [Certbot] to obtain HTTPS certificates, you can set up Nubbe
like so:

- Obtain the certificate:

      certbot certonly -d <domain>

- Allow all local users to access certificates (private keys are still
  protected):

      chmod 0755 /etc/letsencrypt/{live,archive}

- Allow the nubbe user to read the private key:

      chmod 0640 /etc/letsencrypt/live/<domain>/privkey.pem
      chgrp nubbe /etc/letsencrypt/live/<domain>/privkey.pem

- Set the `tls` directive in the Nubbe configuration file:

      tls /etc/letsencrypt/live/<domain>/fullchain.pem /etc/letsencrypt/live/<domain>/privkey.pem

- Configure Certbot to reload Nubbe. Edit
  `/etc/letsencrypt/renewal-hooks/post/nubbe.sh` and add a command to reload
  Nubbe, for instance:

      #!/bin/sh -eu
      systemctl reload nubbed

  Then mark the script as executable:

      chmod 755 /etc/letsencrypt/renewal-hooks/post/nubbe.sh

[Certbot]: https://certbot.eff.org/
