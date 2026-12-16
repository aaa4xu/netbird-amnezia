src:
{
  vendorHash = import ./vendor-hash.nix;
  # All consumers use the same verified vendor tree. Keep the revision in
  # the fixed-output name so a NetBird update still checks the vendor hash.
  overrideModAttrs = {
    name = "netbird-dev-${builtins.substring 0 7 src.rev}-awg-go-modules";
  };
}
