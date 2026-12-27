# Video File Manager

Deletes old episodes from a folder of channels once a day, with a web page for choosing what to keep.

The videos folder should hold one subfolder per channel. Every channel starts with deletion **off**. Turn it on per channel, pick 1 week, 1 month, 6 months or 1 year, and tick **Never delete** on any episode you want to keep for good.

## Install on Unraid

1. **Let Unraid download the image.** After the first build finishes (see the [Actions tab](https://github.com/scheretb/VideoFileManager/actions)), open the [package's settings](https://github.com/users/scheretb/packages/container/videofilemanager/settings) and change its visibility to **Public**. The image holds only the app, none of your files or settings.
2. **Add the container.** In Unraid, go to **Docker > Add Container** and fill in:

   | Field | Value |
   | --- | --- |
   | Name | `VideoFileManager` |
   | Repository | `ghcr.io/scheretb/videofilemanager:latest` |
   | WebUI (advanced view) | `http://[IP]:[PORT:8080]/` |
   | Port | container `8080`, host `8080` or any free port |
   | Path | container `/videos`, host: your videos folder, **Read/Write** |
   | Path | container `/config`, host `/mnt/user/appdata/videofilemanager` |

3. Press **Apply**, then open the web page from the container's icon.

If this repository is public, you can skip the typing in step 2. Run this in the Unraid terminal, then choose **VideoFileManager** under **Template** on the Add Container page:

```
wget -P /boot/config/plugins/dockerMan/templates-user https://raw.githubusercontent.com/scheretb/VideoFileManager/main/unraid/my-VideoFileManager.xml
```

## Update

Every change to `main` is tested and built into a new image by GitHub. In Unraid, press **Check for Updates** on the Docker page, then **apply update**. Your settings live in `/config` and carry over.

## How deletion works

- Cleanup runs daily at 3:00 AM; change this under **Cleanup settings**. A cleanup missed while the container was stopped runs a couple of minutes after it starts.
- An episode's age counts from the day the file arrived in the folder. The app records that date the first time it sees the file. For files that were there before the app, a past move, rename or permissions reset can make them look newer than they are, never older. You can switch to the file's modified date, but some downloaders set that to the publish date.
- Subtitles, thumbnails and metadata files with the same name go with the episode, and so do subfolders left empty. Channel folders always stay.
- Deleted files don't go to a recycle bin. **Deleted files** lists the last 500.
- Files directly in the videos folder, hidden folders, links and non-video files are left alone.
- If your downloader doesn't keep a record of what it already fetched, it may download deleted episodes again.

There is no login, so keep the page on your home network.

## Container variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `PUID`, `PGID` | `99`, `100` | User and group that delete the files (Unraid's `nobody:users`) |
| `TZ` | set by Unraid | Time zone for the cleanup time |

## Development

Go standard library only. `go test ./...` runs the tests. To try it on sample files:

```
VIDEOS_DIR=./sample CONFIG_DIR=./config go run .
```
