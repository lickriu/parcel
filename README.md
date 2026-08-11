# Parcel

Send a file up to 10 GB. The link lasts an hour, a day, or a week. Photos get a small JPEG preview so you can check what you received before downloading the original.

## Run locally

Use Go 1.25+ and Node 22.12+.

```sh
npm --prefix web ci
npm --prefix web run build
go build -o parcel .
./parcel
```

Open [127.0.0.1:8087](http://127.0.0.1:8087). Local links only work on your machine. Run `go test ./...` to test the API without AWS.

## Use S3

Set up AWS credentials on the server. Use a private bucket and grant the server `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject`, `s3:ListMultipartUploadParts` and `s3:AbortMultipartUpload` on `parcel/*`.

The browser uploads 8 MB parts directly to S3. Allow your app's origin in the bucket CORS settings.

```json
[
  {
    "AllowedOrigins": ["http://127.0.0.1:8087"],
    "AllowedMethods": ["PUT"],
    "AllowedHeaders": ["*"]
  }
]
```

```sh
AWS_REGION=us-west-2 S3_BUCKET=your-bucket ./parcel
```

The Go server checks link expiry before signing each download. Keep `DATA_DIR` (default `./data`) on persistent storage for link records and thumbnails, even with S3. Expired files are cleaned up every minute.

This is a single-server app. If you change `ADDR` to serve other devices, use HTTPS and restrict uploads at the proxy. Anyone who can reach the upload endpoint can store files.
