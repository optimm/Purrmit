# Update the Homebrew tap

Download `checksums.txt` from the GitHub release. From the Purrmit repository, run the generator with that release tag and a checkout of `optimm/homebrew-tap`.

```sh
python3 packaging/homebrew/generate.py \
  --tag v0.1.0-alpha.1 \
  --checksums /path/to/checksums.txt \
  --tap-dir /path/to/homebrew-tap
```

The manifest must contain hashes for all four CLI archives and the Apple Silicon desktop ZIP for the chosen tag. Review the resulting `Formula/purrmit.rb` and `Casks/purrmit-desktop.rb` in the tap checkout.
