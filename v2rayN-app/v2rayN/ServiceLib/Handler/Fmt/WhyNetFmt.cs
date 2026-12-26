namespace ServiceLib.Handler.Fmt;

public class WhyNetFmt : BaseFmt
{
    public static ProfileItem? Resolve(string str, out string msg)
    {
        msg = ResUI.ConfigurationFormatIncorrect;

        var parsedUrl = Utils.TryUri(str);
        if (parsedUrl == null)
        {
            return null;
        }

        ProfileItem item = new()
        {
            ConfigType = EConfigType.WhyNet,
            CoreType = ECoreType.sing_box,
            Remarks = parsedUrl.GetComponents(UriComponents.Fragment, UriFormat.Unescaped),
            Address = parsedUrl.IdnHost,
            Port = parsedUrl.Port == -1 ? 443 : parsedUrl.Port,
        };

        var rawUserInfo = Utils.UrlDecode(parsedUrl.UserInfo);
        item.Password = rawUserInfo;

        var query = Utils.ParseQueryString(parsedUrl.Query);
        var mode = GetQueryValue(query, "mode");
        if (mode.IsNullOrEmpty())
        {
            mode = "hybrid";
        }

        var sni = GetQueryValue(query, "sni");
        if (sni.IsNotEmpty())
        {
            item.Sni = sni;
        }

        var pin = GetQueryValue(query, "pinSHA256");
        if (pin.IsNullOrEmpty())
        {
            pin = GetQueryValue(query, "pin_sha256");
        }
        if (pin.IsNullOrEmpty())
        {
            pin = GetQueryValue(query, "pin");
        }
        if (pin.IsNotEmpty())
        {
            item.CertSha = pin;
        }

        var insecure = GetQueryValue(query, "insecure");
        if (insecure.IsNullOrEmpty())
        {
            insecure = GetQueryValue(query, "allowInsecure");
        }
        if (insecure == "1" || insecure.Equals("true", StringComparison.OrdinalIgnoreCase))
        {
            item.AllowInsecure = Global.StringTrue;
        }

        var udpPortStr = GetQueryValue(query, "udpPort");
        if (udpPortStr.IsNullOrEmpty())
        {
            udpPortStr = GetQueryValue(query, "udp_port");
        }
        int? udpPort = int.TryParse(udpPortStr, out var parsedUdpPort) && parsedUdpPort is > 0 and < 65536
            ? parsedUdpPort
            : null;

        var upStr = GetQueryValue(query, "up");
        if (upStr.IsNullOrEmpty())
        {
            upStr = GetQueryValue(query, "up_mbps");
        }
        int? upMbps = int.TryParse(upStr, out var parsedUp) && parsedUp > 0 ? parsedUp : null;

        var downStr = GetQueryValue(query, "down");
        if (downStr.IsNullOrEmpty())
        {
            downStr = GetQueryValue(query, "down_mbps");
        }
        int? downMbps = int.TryParse(downStr, out var parsedDown) && parsedDown > 0 ? parsedDown : null;

        item.SetProtocolExtra(item.GetProtocolExtra() with
        {
            WhyNetMode = mode,
            WhyNetUdpPort = udpPort,
            UpMbps = upMbps,
            DownMbps = downMbps,
        });

        return item;
    }

    public static string? ToUri(ProfileItem? item)
    {
        if (item == null)
        {
            return null;
        }

        var remark = string.Empty;
        if (item.Remarks.IsNotEmpty())
        {
            remark = "#" + Utils.UrlEncode(item.Remarks);
        }

        var extra = item.GetProtocolExtra();
        var dicQuery = new Dictionary<string, string>();
        var mode = extra.WhyNetMode.IsNullOrEmpty() ? "hybrid" : extra.WhyNetMode!;
        dicQuery.Add("mode", Utils.UrlEncode(mode));

        if (item.Sni.IsNotEmpty())
        {
            dicQuery.Add("sni", Utils.UrlEncode(item.Sni));
        }
        if (item.CertSha.IsNotEmpty())
        {
            dicQuery.Add("pinSHA256", Utils.UrlEncode(item.CertSha));
        }
        if (item.GetAllowInsecure())
        {
            dicQuery.Add("insecure", "1");
        }
        if (extra.WhyNetUdpPort is > 0 and < 65536)
        {
            dicQuery.Add("udpPort", extra.WhyNetUdpPort.Value.ToString());
        }
        if (extra.UpMbps is > 0)
        {
            dicQuery.Add("up", extra.UpMbps.Value.ToString());
        }
        if (extra.DownMbps is > 0)
        {
            dicQuery.Add("down", extra.DownMbps.Value.ToString());
        }

        return ToUri(EConfigType.WhyNet, item.Address, item.Port, item.Password, dicQuery, remark);
    }
}
