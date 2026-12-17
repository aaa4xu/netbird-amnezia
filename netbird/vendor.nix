src: {
  vendorHash = import ./vendor-hash.nix;
  # Share the fixed output across packages, but recheck its hash on each upstream update.
  overrideModAttrs.name = "netbird-dev-${builtins.substring 0 7 src.rev}-awg-go-modules";
}
