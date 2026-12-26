package moe.matsuri.nb4a.proxy.tsubasa

import io.nekohasekai.sagernet.ktx.blankAsNull
import io.nekohasekai.sagernet.ktx.linkBuilder
import io.nekohasekai.sagernet.ktx.toLink
import io.nekohasekai.sagernet.ktx.urlSafe
import moe.matsuri.nb4a.SingBoxOptions
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

fun buildSingBoxOutboundTsubasaBean(bean: TsubasaBean): SingBoxOptions.Outbound_TsubasaOptions {
    return SingBoxOptions.Outbound_TsubasaOptions().apply {
        type = "tsubasa"
        server = bean.serverAddress
        server_port = bean.serverPort
        password = bean.password.blankAsNull()
        transport = bean.transport.blankAsNull() ?: "udp"
        obfs_prefix = bean.obfs.blankAsNull()
        look = bean.look.blankAsNull()
        sni = bean.sni.blankAsNull()
        also = bean.also.blankAsNull()
        via = bean.via.blankAsNull()
        fec = bean.fec != false
        mtu = (bean.mtu ?: 1452).takeIf { it in 576..1500 } ?: 1452
        paths = (bean.paths ?: 1).takeIf { it > 0 } ?: 1
    }
}

fun TsubasaBean.toUri(): String {
    val builder = linkBuilder()
        .host(serverAddress)
        .port(serverPort)
    if (!password.isNullOrBlank()) {
        builder.username(password)
    }
    if (!name.isNullOrBlank()) {
        builder.encodedFragment(name.urlSafe())
    }
    if (!transport.isNullOrBlank() && transport != "udp") {
        builder.addQueryParameter("transport", transport)
    }
    if (!obfs.isNullOrBlank() && obfs != "none") {
        builder.addQueryParameter("obfs", obfs)
    }
    if (!look.isNullOrBlank()) {
        builder.addQueryParameter("look", look)
    }
    if (!sni.isNullOrBlank()) {
        builder.addQueryParameter("sni", sni)
    }
    if (!also.isNullOrBlank()) {
        builder.addQueryParameter("also", also)
    }
    if (!via.isNullOrBlank()) {
        builder.addQueryParameter("via", via)
    }
    if (fec == false) {
        builder.addQueryParameter("fec", "0")
    }
    if ((mtu ?: 1452) in 576..1500 && mtu != 1452) {
        builder.addQueryParameter("mtu", mtu.toString())
    }
    if ((paths ?: 1) > 1) {
        builder.addQueryParameter("paths", paths.toString())
    }
    return builder.toLink("tsubasa")
}

fun parseTsubasa(url: String): TsubasaBean {
    val trimmed = url.trim()
    val link = trimmed.replaceFirst("tsubasa://", "https://").toHttpUrlOrNull()
        ?: error("invalid tsubasa link $url")
    return TsubasaBean().apply {
        serverAddress = link.host
        serverPort = link.port
        name = link.fragment ?: ""
        password = if (link.password.isNotEmpty()) "${link.username}:${link.password}" else link.username
        transport = link.queryParameter("transport")?.lowercase()?.ifEmpty { "udp" } ?: "udp"
        obfs = link.queryParameter("obfs")?.lowercase() ?: ""
        look = link.queryParameter("look")?.lowercase() ?: ""
        sni = link.queryParameter("sni") ?: ""
        also = link.queryParameter("also") ?: ""
        via = link.queryParameter("via") ?: ""
        val fecParam = link.queryParameter("fec")
        fec = fecParam == null || fecParam == "1" || fecParam.equals("true", ignoreCase = true)
        mtu = link.queryParameter("mtu")?.toIntOrNull()?.takeIf { it in 576..1500 } ?: 1452
        paths = link.queryParameter("paths")?.toIntOrNull()?.takeIf { it > 0 } ?: 1
    }
}
