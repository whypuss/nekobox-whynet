namespace ServiceLib.Tests.Fmt;

public class WhyNetFmtTests
{
    [Test]
    public async Task Resolve_WhyNetUri_ShouldParseAllFields()
    {
        const string uri = "whynet://1d2a9db5f4c08d8bc4caa000165ced7f@v4.ypuss.com:28443/?mode=hybrid&pinSHA256=60bf23bec4f9e4e7478ef83b9527c749043243fff8edf84a2fda7fe984fb7435&sni=example.com&insecure=1&udpPort=28444&up=100&down=200#why666-whynet-mo";

        var resolved = FmtHandler.ResolveConfig(uri, out _);

        await resolved.Should().NotBeNull();
        await resolved!.ConfigType.Should().BeEqualTo(EConfigType.WhyNet);
        await resolved.CoreType.Should().BeEqualTo(ECoreType.sing_box);
        await resolved.Address.Should().BeEqualTo("v4.ypuss.com");
        await resolved.Port.Should().BeEqualTo(28443);
        await resolved.Password.Should().BeEqualTo("1d2a9db5f4c08d8bc4caa000165ced7f");
        await resolved.Sni.Should().BeEqualTo("example.com");
        await resolved.CertSha.Should().BeEqualTo("60bf23bec4f9e4e7478ef83b9527c749043243fff8edf84a2fda7fe984fb7435");
        await resolved.GetAllowInsecure().Should().BeTrue();
        await resolved.Remarks.Should().BeEqualTo("why666-whynet-mo");

        var extra = resolved.GetProtocolExtra();
        await extra.WhyNetMode.Should().BeEqualTo("hybrid");
        await extra.WhyNetUdpPort.Should().BeEqualTo(28444);
        await extra.UpMbps.Should().BeEqualTo(100);
        await extra.DownMbps.Should().BeEqualTo(200);

        var exported = FmtHandler.GetShareUri(resolved);
        await exported.Should().NotBeNull();
        var roundTrip = FmtHandler.ResolveConfig(exported!, out _);
        await roundTrip.Should().NotBeNull();
        await roundTrip!.Address.Should().BeEqualTo(resolved.Address);
        await roundTrip.Port.Should().BeEqualTo(resolved.Port);
        await roundTrip.Password.Should().BeEqualTo(resolved.Password);
        await roundTrip.CertSha.Should().BeEqualTo(resolved.CertSha);
        await roundTrip.GetProtocolExtra().WhyNetMode.Should().BeEqualTo("hybrid");
    }

    [Test]
    public async Task Resolve_WhyNetMinimalUri_ShouldDefaultPortAndMode()
    {
        var resolved = FmtHandler.ResolveConfig("whynet://secret@1.2.3.4", out _);

        await resolved.Should().NotBeNull();
        await resolved!.Port.Should().BeEqualTo(443);
        await resolved.GetProtocolExtra().WhyNetMode.Should().BeEqualTo("hybrid");
    }
}
