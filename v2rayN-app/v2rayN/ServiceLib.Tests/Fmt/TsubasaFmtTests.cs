namespace ServiceLib.Tests.Fmt;

public class TsubasaFmtTests
{
    [Test]
    public async Task Resolve_TsubasaUri_ShouldRoundTripAllFields()
    {
        const string uri = "tsubasa://mysecret@1.2.3.4:15300?transport=udp&obfs=tls&sni=example.com&fec=1&mtu=1400&paths=4#tsubasa-hk";

        var resolved = FmtHandler.ResolveConfig(uri, out _);

        await resolved.Should().NotBeNull();
        await resolved!.ConfigType.Should().BeEqualTo(EConfigType.Tsubasa);
        await resolved.CoreType.Should().BeEqualTo(ECoreType.sing_box);
        await resolved.Address.Should().BeEqualTo("1.2.3.4");
        await resolved.Port.Should().BeEqualTo(15300);
        await resolved.Password.Should().BeEqualTo("mysecret");
        await resolved.Sni.Should().BeEqualTo("example.com");
        await resolved.Remarks.Should().BeEqualTo("tsubasa-hk");

        var extra = resolved.GetProtocolExtra();
        await extra.TsubasaTransport.Should().BeEqualTo("udp");
        await extra.TsubasaObfs.Should().BeEqualTo("tls");
        await extra.TsubasaFec.Should().BeTrue();
        await extra.TsubasaMtu.Should().BeEqualTo(1400);
        await extra.TsubasaPaths.Should().BeEqualTo(4);

        var exported = FmtHandler.GetShareUri(resolved);
        await exported.Should().NotBeNull();
        var roundTrip = FmtHandler.ResolveConfig(exported!, out _);
        await roundTrip.Should().NotBeNull();
        await roundTrip!.Address.Should().BeEqualTo("1.2.3.4");
        await roundTrip.Password.Should().BeEqualTo("mysecret");
        await roundTrip.GetProtocolExtra().TsubasaObfs.Should().BeEqualTo("tls");
    }

    [Test]
    public async Task Resolve_MasqueWarpUri_ShouldRoundTripAllFields()
    {
        const string uri = "masque://162.159.198.2:443?private-key=PRIVKEY123&public-key=PUBKEY456&ip=172.16.0.2&ipv6=2606%3A4700%3A110%3A%3A2&uri=https%3A%2F%2Fcloudflareaccess.com&sni=www.cloudflareaccess.com&mtu=1280&dns=1.1.1.1%2C8.8.8.8&congestion-controller=bbr#WARP-H3";

        var resolved = FmtHandler.ResolveConfig(uri, out _);

        await resolved.Should().NotBeNull();
        await resolved!.ConfigType.Should().BeEqualTo(EConfigType.MASQUE);
        await resolved.CoreType.Should().BeEqualTo(ECoreType.sing_box);
        await resolved.Address.Should().BeEqualTo("162.159.198.2");
        await resolved.Port.Should().BeEqualTo(443);
        await resolved.Sni.Should().BeEqualTo("www.cloudflareaccess.com");
        await resolved.Remarks.Should().BeEqualTo("WARP-H3");

        var extra = resolved.GetProtocolExtra();
        await extra.WarpPrivateKey.Should().BeEqualTo("PRIVKEY123");
        await extra.WarpPublicKey.Should().BeEqualTo("PUBKEY456");
        await extra.MasqueUri.Should().BeEqualTo("https://cloudflareaccess.com");
        await extra.MasqueMtu.Should().BeEqualTo(1280);
        await extra.MasqueCongestionController.Should().BeEqualTo("bbr");

        var exported = FmtHandler.GetShareUri(resolved);
        await exported.Should().NotBeNull();
        var roundTrip = FmtHandler.ResolveConfig(exported!, out _);
        await roundTrip.Should().NotBeNull();
        await roundTrip!.GetProtocolExtra().WarpPrivateKey.Should().BeEqualTo("PRIVKEY123");
        await roundTrip.GetProtocolExtra().WarpPublicKey.Should().BeEqualTo("PUBKEY456");
    }
}
