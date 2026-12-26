namespace ServiceLib.Handler.Fmt;

public class MasqueFmt : BaseFmt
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
            ConfigType = EConfigType.MASQUE,
            CoreType = ECoreType.sing_box,
            Remarks = parsedUrl.GetComponents(UriComponents.Fragment, UriFormat.Unescaped),
            Address = parsedUrl.IdnHost,
            Port = parsedUrl.Port == -1 ? 443 : parsedUrl.Port,
        };

        var query = Utils.ParseQueryString(parsedUrl.Query);
        var privKey = GetQueryValue(query, "private-key");
        if (privKey.IsNullOrEmpty()) privKey = GetQueryValue(query, "private_key");
        if (privKey.IsNullOrEmpty()) privKey = Utils.UrlDecode(parsedUrl.UserInfo);

        var pubKey = GetQueryValue(query, "public-key");
        if (pubKey.IsNullOrEmpty()) pubKey = GetQueryValue(query, "public_key");

        var ip = GetQueryValue(query, "ip");
        if (ip.IsNullOrEmpty()) ip = "172.16.0.2";
        var ipv6 = GetQueryValue(query, "ipv6");
        var warpAddress = ipv6.IsNotEmpty() ? $"{ip},{ipv6}" : ip;

        var uri = GetQueryValue(query, "uri");
        if (uri.IsNullOrEmpty()) uri = "https://cloudflareaccess.com";

        var sni = GetQueryValue(query, "sni");
        if (sni.IsNullOrEmpty()) sni = "www.cloudflareaccess.com";
        item.Sni = sni;

        int? mtu = int.TryParse(GetQueryValue(query, "mtu"), out var parsedMtu) && parsedMtu is >= 576 and <= 1500
            ? parsedMtu
            : 1280;

        var dns = GetQueryValue(query, "dns");
        if (dns.IsNullOrEmpty()) dns = "1.1.1.1,8.8.8.8";

        var cc = GetQueryValue(query, "congestion-controller");
        if (cc.IsNullOrEmpty()) cc = GetQueryValue(query, "congestion_controller");
        if (cc.IsNullOrEmpty()) cc = "bbr";

        item.SetProtocolExtra(item.GetProtocolExtra() with
        {
            WarpPrivateKey = privKey.NullIfEmpty(),
            WarpPublicKey = pubKey.NullIfEmpty(),
            WarpAddress = warpAddress.NullIfEmpty(),
            MasqueUri = uri.NullIfEmpty(),
            MasqueMtu = mtu,
            MasqueDns = dns.NullIfEmpty(),
            MasqueCongestionController = cc.NullIfEmpty(),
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
        if (extra.WarpPrivateKey.IsNotEmpty())
        {
            dicQuery.Add("private-key", Utils.UrlEncode(extra.WarpPrivateKey!));
        }
        if (extra.WarpPublicKey.IsNotEmpty())
        {
            dicQuery.Add("public-key", Utils.UrlEncode(extra.WarpPublicKey!));
        }
        if (extra.WarpAddress.IsNotEmpty())
        {
            var parts = extra.WarpAddress!.Split(',', StringSplitOptions.RemoveEmptyEntries | StringSplitOptions.TrimEntries);
            foreach (var p in parts)
            {
                if (p.Contains(':'))
                {
                    if (!dicQuery.ContainsKey("ipv6")) dicQuery.Add("ipv6", Utils.UrlEncode(p.Split('/')[0]));
                }
                else
                {
                    if (!dicQuery.ContainsKey("ip")) dicQuery.Add("ip", Utils.UrlEncode(p.Split('/')[0]));
                }
            }
        }
        if (extra.MasqueUri.IsNotEmpty())
        {
            dicQuery.Add("uri", Utils.UrlEncode(extra.MasqueUri!));
        }
        if (item.Sni.IsNotEmpty())
        {
            dicQuery.Add("sni", Utils.UrlEncode(item.Sni));
        }
        if (extra.MasqueMtu is >= 576 and <= 1500)
        {
            dicQuery.Add("mtu", extra.MasqueMtu.Value.ToString());
        }
        if (extra.MasqueDns.IsNotEmpty())
        {
            dicQuery.Add("dns", Utils.UrlEncode(extra.MasqueDns!));
        }
        if (extra.MasqueCongestionController.IsNotEmpty())
        {
            dicQuery.Add("congestion-controller", Utils.UrlEncode(extra.MasqueCongestionController!));
        }

        return ToUri(EConfigType.MASQUE, item.Address, item.Port, string.Empty, dicQuery, remark);
    }
}
