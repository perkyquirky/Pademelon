# Images: ISOs and disk images

The **images** dialog puts installer ISOs and disk images into a dataset on the NAS. You can upload a file from your computer, or let the NAS download it from a URL. The create wizard and the edit dialog then use these images. The images dialog needs tier 3. Refer to [access.md](access.md#tiers).

## The image location

The image location is the dataset that holds the images, for example `tank/isos`. Choose it in the **settings** dialog. The browser keeps the choice, so each browser has its own setting. The create wizard shows a note if no image location is set.

## File types

| Type | Extensions | Use |
|---|---|---|
| Installer | `.iso` | A CD-ROM for the create wizard and the edit dialog. |
| Disk image | `.qcow2`, `.qed`, `.raw`, `.vdi`, `.vhdx`, `.vmdk` | The first content of a new disk. Refer to [vm-creation.md](vm-creation.md#from-a-disk-image). |
| Disk image | `.img` | Saved as `.raw`. Refer to [The .img name](#the-img-name). |
| Compressed | `.xz`, `.gz` after one of the names above | Download from a URL only. Pademelon decompresses it on the way. |

### The .img name

An `.img` file is usually a raw disk or a qcow2 disk. TrueNAS imports disk images only with the extensions in the table above, and it chooses the direction of the import by the extension. Thus Pademelon saves an `.img` file as `.raw`. For example, `noble-server-cloudimg-amd64.img` becomes `noble-server-cloudimg-amd64.raw`. The import tool reads the real format from the content of the file, not from the name, so a qcow2 file with a `.raw` name imports correctly. The dialog shows the name that it saves.

## Upload from your computer

1. Open the **images** dialog.
2. Set the source to **this computer**.
3. Choose the file.
4. Optional: paste the SHA-256 hash that the publisher gives.
5. Click **upload**.

The browser sends the file through Pademelon to the `/_upload` endpoint of TrueNAS. The container keeps no copy. At 100%, the browser has sent all bytes, and the bar shows "TrueNAS writes the file" until TrueNAS ends the write. Keep the page open until the upload ends. A progress bar shows the upload, and the stop button cancels it. One upload can take up to one hour.

A browser cannot decompress an `.xz` file. Thus the dialog refuses a compressed file. Download it from a URL, or decompress it on your computer first.

## Download from a URL

1. Open the **images** dialog.
2. Set the source to **a URL**.
3. Paste the URL. The file name comes from the last part of the URL path. The dialog shows the name that it saves, without `.xz` or `.gz`. **download** stays off until the name ends in one of the file types.
4. Optional: paste the SHA-256 hash.
5. Click **download**.

A download needs a login token, also on a setup that is open without one. The NAS does not download the file itself. Pademelon downloads it and sends the bytes to the NAS while they arrive. The container keeps no copy, so the image size has no limit in the container.

The download runs on the server, so you can close the page. The dialog shows the progress, and the stop button cancels the download. Two downloads run at the same time, and more wait. One download can take up to 6 hours. A download follows up to 5 redirects.

Rules for the URL:

- It must start with `http://` or `https://`. A redirect must go to `http` or `https` too.
- Pademelon never connects to loopback, link-local (for example `169.254.169.254`), multicast or reserved addresses.
- Pademelon does not connect to private LAN addresses (`10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, `100.64.0.0/10` and `fc00::/7`) unless you set `PADAMELON_IMAGE_URL_ALLOW_LAN=true`.
- The rules apply to each connection, after the DNS lookup and after each redirect, so a redirect or a DNS answer cannot get past them.
- Pademelon does not use a proxy (`HTTPS_PROXY`), because the check must see the address of the server.

CAUTION: `PADAMELON_IMAGE_URL_ALLOW_LAN=true` lets each user with the token make Pademelon fetch a URL from any host on your LAN, also the TrueNAS host. Set it only if you download from a mirror on your LAN.
- The download list and the log show the URL without its user, password and query, because these can hold a secret.

### Compressed downloads

Many publishers ship disk images compressed, for example `haos_ova-16.0.qcow2.xz`. If the name ends in `.xz` or `.gz`, Pademelon decompresses the file while it downloads. The NAS gets only the decompressed image. The progress bar counts the compressed bytes.

## The SHA-256 check

The SHA-256 field is optional, for both sources. Publishers give the hash of the file that they publish. Pademelon calculates the hash while the bytes stream to TrueNAS, and compares it at the end. The browser does not calculate the hash, because a browser can hash only a file that is fully in memory.

- For a compressed download, the hash is of the compressed file, as the publisher gives it.
- If the hash is different, the job fails. TrueNAS can keep the file that it got, and the message names it. Delete it in TrueNAS. A stopped transfer can also leave a part of the file.
- Without a hash, the job does not check the file. The message tells you that the file was not checked.
