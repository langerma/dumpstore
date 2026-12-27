PORTNAME=	dumpstore
DISTVERSIONPREFIX=	v
DISTVERSION=	0.5.0
CATEGORIES=	sysutils

MAINTAINER=	langer.markus@gmail.com
COMMENT=	Web UI for ZFS pools, datasets, snapshots, and file shares
WWW=		https://github.com/langerma/dumpstore

LICENSE=	BSD2CLAUSE
LICENSE_FILE=	${WRKSRC}/LICENSE

RUN_DEPENDS=	${PYTHON_PKGNAMEPREFIX}ansible-core>0:sysutils/py-ansible-core@${PY_FLAVOR}

USES=		go:1.26+,modules python:run
USE_RC_SUBR=	dumpstore

GO_MODULE=	github.com/langerma/dumpstore
GO_TARGET=	.:${PREFIX}/sbin/dumpstore
GO_LDFLAGS=	-X main.version=${DISTVERSIONFULL}

SUB_FILES=	pkg-message

post-install:
	@${MKDIR} ${STAGEDIR}${DATADIR} ${STAGEDIR}${ETCDIR} \
		${STAGEDIR}${PREFIX}/etc/newsyslog.conf.d
	${INSTALL_DATA} ${FILESDIR}/newsyslog.conf \
		${STAGEDIR}${PREFIX}/etc/newsyslog.conf.d/dumpstore.conf.sample
	cd ${WRKSRC} && ${COPYTREE_SHARE} "playbooks static" ${STAGEDIR}${DATADIR}

.include <bsd.port.mk>
