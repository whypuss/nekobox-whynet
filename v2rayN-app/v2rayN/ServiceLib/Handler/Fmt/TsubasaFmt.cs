namespace ServiceLib.Handler.Fmt;

public class TsubasaFmt : BaseFmt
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
            ConfigType = EConfigType.Tsubasa,
            CoreType = ECoreType.sing_box,
            Remarks = parsedUrl.GetComponents(UriComponents.Fragment, UriFormat.Unescaped),
            Address = parsedUrl.IdnHost,
            Port = parsedUrl.Port == -1 ? 15300 : parsedUrl.Port,
            Password = Utils.UrlDecode(parsedUrl.UserInfo),
        };

        var query = Utils.ParseQueryString(parsedUrl.Query);
        var transport = GetQueryValue(query, "transport").ToLowerInvariant();
        if (transport.IsNullOrEmpty() || transport == "tcp")
        {
            transport = "udp";
        }
        var obfs = GetQueryValue(query, "obfs").ToLowerInvariant();
        var look = GetQueryValue(query, "look").ToLowerInvariant();
        var sni = GetQueryValue(query, "sni");
        var also = GetQueryValue(query, "also");
        var via = GetQueryValue(query, "via");

        var fecStr = GetQueryValue(query, "fec");
        var fec = fecStr.IsNullOrEmpty() || fecStr == "1" || fecStr.Equals("true", StringComparison.OrdinalIgnoreCase);

        int? mtu = int.TryParse(GetQueryValue(query, "mtu"), out var parsedMtu) && parsedMtu is >= 576 and <= 1500
            ? parsedMtu
            : null;
        int? paths = int.TryParse(GetQueryValue(query, "paths"), out var parsedPaths) && parsedPaths > 0
            ? parsedPaths
            : null;

        if (sni.IsNotEmpty())
        {
            item.Sni = sni;
        }

        item.SetProtocolExtra(item.GetProtocolExtra() with
        {
            TsubasaTransport = transport,
            TsubasaObfs = obfs.NullIfEmpty(),
            TsubasaLook = look.NullIfEmpty(),
            TsubasaAlso = also.NullIfEmpty(),
            TsubasaVia = via.NullIfEmpty(),
            TsubasaFec = fec,
            TsubasaMtu = mtu,
            TsubasaPaths = paths,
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
        if (extra.TsubasaTransport.IsNotEmpty() && extra.TsubasaTransport != "udp")
        {
            dicQuery.Add("transport", Utils.UrlEncode(extra.TsubasaTransport!));
        }
        if (extra.TsubasaObfs.IsNotEmpty() && extra.TsubasaObfs != "none")
        {
            dicQuery.Add("obfs", Utils.UrlEncode(extra.TsubasaObfs!));
        }
        if (extra.TsubasaLook.IsNotEmpty())
        {
            dicQuery.Add("look", Utils.UrlEncode(extra.TsubasaLook!));
        }
        if (item.Sni.IsNotEmpty())
        {
            dicQuery.Add("sni", Utils.UrlEncode(item.Sni));
        }
        if (extra.TsubasaAlso.IsNotEmpty())
        {
            dicQuery.Add("also", Utils.UrlEncode(extra.TsubasaAlso!));
        }
        if (extra.TsubasaVia.IsNotEmpty())
        {
            dicQuery.Add("via", Utils.UrlEncode(extra.TsubasaVia!));
        }
        if (extra.TsubasaFec == false)
        {
            dicQuery.Add("fec", "0");
        }
        if (extra.TsubasaMtu is >= 576 and <= 1500)
        {
            dicQuery.Add("mtu", extra.TsubasaMtu.Value.ToString());
        }
        if (extra.TsubasaPaths is > 1)
        {
            dicQuery.Add("paths", extra.TsubasaPaths.Value.ToString());
        }

        return ToUri(EConfigType.Tsubasa, item.Address, item.Port, item.Password, dicQuery, remark);
    }
}
