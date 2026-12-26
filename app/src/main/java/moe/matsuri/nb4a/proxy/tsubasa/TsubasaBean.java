package moe.matsuri.nb4a.proxy.tsubasa;

import androidx.annotation.NonNull;

import com.esotericsoftware.kryo.io.ByteBufferInput;
import com.esotericsoftware.kryo.io.ByteBufferOutput;

import org.jetbrains.annotations.NotNull;

import io.nekohasekai.sagernet.fmt.AbstractBean;
import io.nekohasekai.sagernet.fmt.KryoConverters;

public class TsubasaBean extends AbstractBean {

    public static final Creator<TsubasaBean> CREATOR = new CREATOR<TsubasaBean>() {
        @NonNull
        @Override
        public TsubasaBean newInstance() {
            return new TsubasaBean();
        }

        @Override
        public TsubasaBean[] newArray(int size) {
            return new TsubasaBean[size];
        }
    };

    public String password;
    public String transport; // udp | faketcp | faketcp-auto
    public String obfs;      // tls | none
    public String look;      // "" | quic | tls
    public String sni;
    public String also;
    public String via;
    public Boolean fec;
    public Integer mtu;
    public Integer paths;

    @Override
    public void initializeDefaultValues() {
        super.initializeDefaultValues();
        if (serverPort == null || serverPort <= 0) serverPort = 15300;
        if (password == null) password = "";
        if (transport == null || transport.isEmpty()) transport = "udp";
        if (obfs == null) obfs = "tls";
        if (look == null) look = "";
        if (sni == null) sni = "";
        if (also == null) also = "";
        if (via == null) via = "";
        if (fec == null) fec = true;
        if (mtu == null || mtu <= 0) mtu = 1452;
        if (paths == null || paths <= 0) paths = 1;
    }

    @Override
    public void serialize(ByteBufferOutput output) {
        output.writeInt(0);
        super.serialize(output);
        output.writeString(password);
        output.writeString(transport);
        output.writeString(obfs);
        output.writeString(look);
        output.writeString(sni);
        output.writeString(also);
        output.writeString(via);
        output.writeBoolean(fec == null || fec);
        output.writeInt(mtu != null ? mtu : 1452);
        output.writeInt(paths != null ? paths : 1);
    }

    @Override
    public void deserialize(ByteBufferInput input) {
        int version = input.readInt();
        super.deserialize(input);
        password = input.readString();
        transport = input.readString();
        obfs = input.readString();
        look = input.readString();
        sni = input.readString();
        also = input.readString();
        via = input.readString();
        fec = input.readBoolean();
        mtu = input.readInt();
        paths = input.readInt();
    }

    @NotNull
    @Override
    public TsubasaBean clone() {
        return KryoConverters.deserialize(new TsubasaBean(), KryoConverters.serialize(this));
    }
}
