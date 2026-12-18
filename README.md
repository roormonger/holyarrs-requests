# HolyArrs plugin for Silo

Adds requests to [Silo](https://github.com/Silo-Server/silo-server) by sending
them to [HolyArrs](https://github.com/HolyArrs/HolyArrs). Silo keeps track of
who asked for what; HolyArrs finds and downloads it.

## Install

1. In HolyArrs, go to **Settings > API** and make an API key with the owner
   account.
2. In Silo, open **Admin > Plugins**, choose **Add repository**, and enter this
   URL:

   ```text
   https://raw.githubusercontent.com/roormonger/holyarrs-requests/main/catalog.json
   ```

   Then install **HolyArrs Requests**. To install by hand instead, download the `plugin-<os>-<arch>` file that matches your
   server from the [latest release](https://github.com/roormonger/holyarrs-requests/releases/latest)
   and use **Install from a file**.
3. In Silo's request settings, under **Servers**, choose **Add server**, pick
   HolyArrs, enter its address (such as `http://192.168.1.10:6262`) and the API
   key, then press **Test** and save.

The address must be reachable from the Silo server. If Silo runs in Docker,
`localhost` means the Silo container, so use the machine's IP address or the
HolyArrs container name.

HolyArrs needs a movie library folder and a show library folder set up,
otherwise it refuses requests.

## What it does

- Sends approved movie and series requests, including single seasons.
- Approves them in HolyArrs too, so nobody has to approve twice. The approval
  note says who asked in Silo.
- Reports download progress and completion back to Silo.
- Turn on **Also request 4K copies** on the server to allow 4K requests.

In HolyArrs, every request belongs to the owner of the API key.

## Network access

The plugin connects only to the HolyArrs address you configure, using your API
key. It sends the title's TMDB, TVDB or IMDb id, the seasons asked for and the
Silo username of the requester.

## Support

[Open an issue](https://github.com/roormonger/holyarrs-requests/issues), or email
<chief@regularsizechief.com>.
Maintained by [roormonger](https://github.com/roormonger).

## Development

Needs Go 1.26 or newer.

```sh
go vet ./...
go test ./...
go build -trimpath -o plugin .
```

Releases are cut by pushing a `v<version>` tag; see [CONTRIBUTING.md](CONTRIBUTING.md).

Licensed under the [MIT License](LICENSE).
